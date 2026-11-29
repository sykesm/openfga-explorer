package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/sykesm/openfga-explorer/internal/config"
	"github.com/sykesm/openfga-explorer/internal/schema"
)

// instanceGraph is the JSON of handleInstanceGraph.
type instanceGraph struct {
	// Objects are the instances fully read: every relation, both directions.
	Objects []string `json:"objects"`
	// Incomplete are instances a limit kept from being fully read; Limit
	// says which. Their edges that were read are in Elements.
	Incomplete []string `json:"incomplete,omitempty"`
	Limit      string   `json:"limit,omitempty"`
	// Elements are Cytoscape elements, each once: the instances, their edges
	// in both directions, their peers, and count nodes for relations with
	// many edges (as in the instance panel).
	Elements []graphElement `json:"elements"`
	// Errors are relations that could not be read ("object relation: error").
	Errors []string `json:"errors,omitempty"`
}

// expansionLimits are the limits for the person making the request: admins
// get their own (higher, still bounded).
func (s *Server) expansionLimits(r *http.Request) config.ExpansionLimits {
	if identity(r).Admin() {
		return s.cfg.GraphExpansion.Admin
	}
	return s.cfg.GraphExpansion.ExpansionLimits
}

// expandMax is how many instances one expansion may read for this person,
// or 0 when expanding is off.
func (s *Server) expandMax(r *http.Request) int {
	if !s.cfg.GraphExpansion.Enabled {
		return 0
	}
	return s.expansionLimits(r).MaxInstances
}

// handleInstanceGraph returns the instance graph around one or more
// instances (object=type:id, repeated): the edges their instance panels and
// Incoming tabs show, in both directions, without rendering the panels.
// Expanding reads several instances at once, so it is bounded per person
// (graph_expansion): instances per request, a read budget, a time limit, one
// at a time, and a rate. What a limit cut short is reported, not hidden.
// instancePanelsFor turns the objects asked for (at most max) into the
// panels to read, failing on none, too many, or one the model has no type for.
func instancePanelsFor(m *schema.Model, objs []string, max int) ([]*instancePanel, error) {
	switch {
	case len(objs) == 0:
		return nil, errors.New("choose an instance (object=type:id)")
	case len(objs) > max:
		return nil, fmt.Errorf("at most %d instances at a time", max)
	}
	panels := make([]*instancePanel, len(objs))
	for i, obj := range objs {
		typ, _, ok := schema.SplitObject(obj)
		t := m.Types[typ]
		if !ok || t == nil {
			return nil, fmt.Errorf("invalid object %q", obj)
		}
		panels[i] = &instancePanel{Object: obj, Type: t}
	}
	return panels, nil
}

// mergeInstanceGraph joins the read panels into one graph: an instance is
// complete when every relation was read in both directions (a read that
// failed counts as read, and is reported), each element appears once, and an
// instance not fully read is not marked expanded. patch gives a panel's
// elements (graphPatch).
func mergeInstanceGraph(panels []*instancePanel, patch func(*instancePanel) instancePatch) instanceGraph {
	g := instanceGraph{Objects: []string{}, Elements: []graphElement{}}
	seen := map[string]int{} // element ID → its index in g.Elements
	for _, p := range panels {
		complete := true
		note := func(rel string, es edgeSet) {
			switch {
			case es.Unread:
				complete = false
			case es.Err != "":
				g.Errors = append(g.Errors, fmt.Sprintf("%s %s: %s", p.Object, rel, es.Err))
			}
		}
		for _, o := range p.Out {
			note(o.Rel.Name, o.edgeSet)
		}
		for _, in := range p.In {
			note(in.In.ObjectType+"#"+in.In.Relation, in.edgeSet)
		}
		if complete {
			g.Objects = append(g.Objects, p.Object)
		} else {
			g.Incomplete = append(g.Incomplete, p.Object)
		}
		for _, el := range patch(p).Elements {
			id := el.Data.ID
			if !complete && id == p.Object {
				el.Data.Focus = false // not expanded: it was not fully read
			}
			if i, ok := seen[id]; ok {
				// An expanded instance may first come as another's peer:
				// keep the mark that it was expanded.
				g.Elements[i].Data.Focus = g.Elements[i].Data.Focus || el.Data.Focus
				continue
			}
			seen[id] = len(g.Elements)
			g.Elements = append(g.Elements, el)
		}
	}
	return g
}

func (s *Server) handleInstanceGraph(w http.ResponseWriter, r *http.Request, v *view) {
	if !s.cfg.GraphExpansion.Enabled {
		s.failJSON(w, r, http.StatusForbidden, errors.New("expanding the instance graph is turned off (graph_expansion.enabled)"))
		return
	}
	lim := s.expansionLimits(r)
	panels, err := instancePanelsFor(v.Model, r.URL.Query()["object"], lim.MaxInstances)
	if err != nil {
		s.failJSON(w, r, http.StatusBadRequest, err)
		return
	}
	done, err := s.expand.start(identity(r).Name, lim.PerMinute, time.Now())
	if err != nil {
		s.failJSON(w, r, http.StatusTooManyRequests, err)
		return
	}
	defer done()
	ctx, cancel := context.WithTimeout(r.Context(), lim.Timeout)
	defer cancel()
	ctx = context.WithValue(ctx, readBudgetKey{}, &budget{max: int64(lim.MaxReads)})
	// Each instance reads up to 8 relations at a time; read 4 instances at a
	// time, in the order asked (nearest first), so the budget goes to those.
	each(panels, 4, func(p *instancePanel) {
		s.readOut(ctx, v, p)
		s.readIn(ctx, v, p)
	})
	g := mergeInstanceGraph(panels, s.graphPatch)
	if len(g.Incomplete) > 0 {
		g.Limit = fmt.Sprintf("the read budget (%d reads)", lim.MaxReads)
		if ctx.Err() != nil {
			g.Limit = fmt.Sprintf("the time limit (%v)", lim.Timeout)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(g)
}

// failJSON reports a failed API request as {"error": "…"}.
func (s *Server) failJSON(w http.ResponseWriter, r *http.Request, status int, err error) {
	s.log.Warn("request failed", "path", r.URL.Path, "err", err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(failStatus(status, err))
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// graphElement is an instance-graph element for Cytoscape (explore.js).
type graphElement = cyElement[graphData]

// graphData is an instance-graph node's or edge's data. Nodes are
// instances (Type, Focus when expanded) or count nodes (Kind "count", with
// the Chooser that lists their edges and the Owner instance); edges carry
// Source, Target and Relation.
type graphData struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Type     string `json:"type,omitempty"`
	Focus    bool   `json:"focus,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Chooser  string `json:"chooser,omitempty"`
	Owner    string `json:"owner,omitempty"`
	Source   string `json:"source,omitempty"`
	Target   string `json:"target,omitempty"`
	Relation string `json:"relation,omitempty"`
}

// instancePatch is the part of the instance graph an instance panel adds.
type instancePatch struct {
	Focus    string         `json:"focus"`
	Elements []graphElement `json:"elements"`
}

// graphPatch converts an instance panel into Cytoscape elements: the focus
// node, its low-cardinality edges, and one "count" node per high-cardinality
// relation that opens the edge chooser when clicked.
func (s *Server) graphPatch(p *instancePanel) instancePatch {
	var els []graphElement
	seen := map[string]bool{}
	node := func(d graphData) {
		if seen[d.ID] {
			return
		}
		seen[d.ID] = true
		if d.Label == "" {
			d.Label = s.displayObject(d.ID)
		}
		d.Type, _, _ = schema.SplitObject(d.ID) // count nodes ("type:id|out|rel") take their owner's type, for color
		els = append(els, graphElement{Group: "nodes", Data: d})
	}
	edge := func(e edgeView) {
		g := e.GraphData()
		if seen[g.ID] {
			return
		}
		seen[g.ID] = true
		node(graphData{ID: e.Peer})
		els = append(els, graphElement{Group: "edges", Data: graphData{ID: g.ID, Source: g.Source, Target: g.Target, Label: g.Label, Relation: g.Relation}})
	}
	count := func(id, label, chooser string, e graphData) {
		node(graphData{ID: id, Label: label, Kind: "count", Chooser: chooser, Owner: p.Object})
		e.ID = id + "|e"
		els = append(els, graphElement{Group: "edges", Data: e, Classes: "count"})
	}
	node(graphData{ID: p.Object, Focus: true})
	for _, o := range p.Out {
		switch {
		case o.Inline:
			for _, e := range o.Edges {
				edge(e)
			}
		case !o.Empty() && o.Err == "":
			id := p.Object + "|out|" + o.Rel.Name
			count(id, o.Count+" "+o.Rel.Name, "out-"+o.Rel.Name, graphData{Source: id, Target: p.Object, Label: o.Rel.Name, Relation: o.Rel.Name})
		}
	}
	for _, in := range p.In {
		name := in.In.ObjectType + "#" + in.In.Relation
		switch {
		case in.Inline:
			for _, e := range in.Edges {
				edge(e)
			}
		case !in.Empty() && in.Err == "":
			id := p.Object + "|in|" + name
			count(id, in.Count+" "+name, "in-"+name, graphData{Source: p.Object, Target: id, Label: in.In.Relation, Relation: in.In.Relation})
		}
	}
	return instancePatch{Focus: p.Object, Elements: els}
}
