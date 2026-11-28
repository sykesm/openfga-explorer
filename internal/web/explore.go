package web

import (
	"fmt"
	"net/http"

	"github.com/sykesm/openfga-explorer/internal/schema"
)

// lowCardinality is the number of edges shown inline before switching to a count and chooser.
const lowCardinality = 8

func (s *Server) handleExplore(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	s.withStoreName(r.Context(), v)
	q := r.URL.Query()
	v.Title, v.Active = "Explore", "explore"
	typ := q.Get("type")
	if _, ok := v.Model.Types[typ]; !ok {
		typ = ""
	}
	d := &exploreData{Type: typ, ID: q.Get("id"), Relation: q.Get("relation"), Many: len(v.Model.TypeNames) > manyTypes,
		Large: len(v.Model.TypeNames) > largeModel}
	d.Modules = v.Model.Modules()
	d.ExpandMax = s.expandMax(r)
	if d.Many {
		d.Hubs = v.Model.HubTypes(8)
		ext := map[string][]string{}
		for _, mod := range d.Modules {
			for _, e := range mod.Extends {
				ext[e.Type] = append(ext[e.Type], mod.Name)
			}
		}
		for _, tn := range v.Model.TypeNames {
			t := v.Model.Types[tn]
			d.Index = append(d.Index, typeEntry{T: tn, R: t.RelationNames, M: t.Source.Module, X: ext[tn]})
		}
	}
	v.Data = d
	s.render(w, "explore", v)
}

// largeModel is the type count above which the type graph starts empty
// (a whole model that size can't be read) and shows neighborhoods instead.
const largeModel = 40

type exploreData struct {
	Type, ID, Relation string
	// Many: the type list becomes a search with recents and starting points.
	Many bool
	// Large: the type graph starts empty until a type is chosen.
	Large bool
	// Hubs are the most connected types, offered as starting points.
	Hubs []string
	// Index is every type with its relations, for searching in the browser.
	Index []typeEntry
	// Modules of a modular model (nil otherwise): types are grouped by module.
	Modules []schema.Module
	// ExpandMax is how many instances one expansion of the instance graph may
	// read for this person (graph_expansion); 0 when expanding is off.
	ExpandMax int
}

type typeEntry struct {
	T string   `json:"t"`
	R []string `json:"r"`
	// M is the module defining the type; X the modules extending it.
	M string   `json:"m,omitempty"`
	X []string `json:"x,omitempty"`
}

type typePanel struct {
	Type     *schema.Type
	Groups   []relGroup
	Incoming []schema.Incoming
	Hint     string
	Pick     pickerData
}

type relGroup struct {
	Kind      schema.Kind
	Relations []relView
}

type relView struct {
	*schema.Relation
	Deps []schema.Dependency
	// Findings are the model checks about this relation.
	Findings []schema.Finding
}

func (s *Server) handleTypePanel(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	typ := r.URL.Query().Get("type")
	t, ok := v.Model.Types[typ]
	if !ok {
		s.fail(w, r, http.StatusNotFound, fmt.Errorf("type %q is not in the model", typ))
		return
	}
	p := typePanel{Type: t, Incoming: v.Model.IncomingFor(typ), Hint: s.rule(typ).Hint}
	byKind := t.ByKind()
	for _, k := range []schema.Kind{schema.Direct, schema.Derived, schema.Hybrid} {
		g := relGroup{Kind: k}
		for _, rel := range byKind[k] {
			g.Relations = append(g.Relations, relView{Relation: rel, Deps: v.Model.Dependencies(rel), Findings: schema.FindingsFor(v.Model.Check(), typ, rel.Name)})
		}
		p.Groups = append(p.Groups, g)
	}
	p.Pick = pickerData{Field: "inst", Types: []pickerType{{Value: typ, Label: typ, Hint: s.rule(typ).Hint}}, Mode: "explore"}
	v.Data = p
	s.render(w, "type-panel", v)
}
