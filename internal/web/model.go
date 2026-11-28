package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/openfga/language/pkg/go/transformer"
	"github.com/sykesm/openfga-explorer/internal/schema"
)

type modelPage struct {
	Models []*openfgav1.AuthorizationModel
	// Modular models: the modules, the files rebuilt from module metadata,
	// the fga.mod manifest, and the combined DSL annotated with sources.
	Modules  []schema.Module
	Files    []schema.ModuleFile
	Manifest string
	Combined string
	FilesErr string
	// Findings are the model checks.
	Findings []schema.Finding
}

func (s *Server) handleModel(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	s.withStoreName(r.Context(), v)
	models, err := s.fga.ListModels(r.Context(), v.StoreID, 50)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	page := modelPage{Models: models, Findings: v.Model.Check()}
	if v.Model.Modular {
		page.Modules = v.Model.Modules()
		if files, manifest, err := v.Model.ModuleFiles(); err != nil {
			page.FilesErr = err.Error()
		} else {
			page.Files, page.Manifest = files, manifest
		}
		if dsl, err := transformer.TransformJSONProtoToDSL(v.Model.Proto, transformer.WithIncludeSourceInformation(true)); err == nil {
			page.Combined = dsl
		}
	}
	v.Title, v.Active, v.Data = "Model", "model", page
	s.render(w, "model", v)
}

// diffPage compares the viewed model (New) with an older version (Base).
type diffPage struct {
	Models  []*openfgav1.AuthorizationModel
	BaseID  string
	Diff    *schema.ModelDiff
	NoOlder bool
	// Live offers "check real people" (admins, live queries enabled).
	Live bool
}

// handleModelDiff compares the viewed model with ?base=<model id>, by
// default the version before it.
func (s *Server) handleModelDiff(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	s.withStoreName(r.Context(), v)
	models, err := s.fga.ListModels(r.Context(), v.StoreID, 50)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	page := &diffPage{Models: models, BaseID: r.URL.Query().Get("base"), Live: s.liveAllowed(r)}
	if page.BaseID == "" {
		// Models are listed newest first: the base is the one after this.
		for i, m := range models {
			if m.GetId() == v.ModelID && i+1 < len(models) {
				page.BaseID = models[i+1].GetId()
			}
		}
	}
	v.Title, v.Active, v.Data = "Model changes", "model", page
	if page.BaseID == "" {
		page.NoOlder = true
		s.render(w, "model-diff", v)
		return
	}
	base, err := s.model(r.Context(), v.StoreID, page.BaseID)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, fmt.Errorf("base model %s: %w", page.BaseID, err))
		return
	}
	page.Diff = schema.Diff(base.m, v.Model)
	s.render(w, "model-diff", v)
}

// ---- schema graph ------------------------------------------------------------

// handleTypeIndex lists every type with its relations and module, for
// searching in the browser (the command palette).
func (s *Server) handleTypeIndex(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	out := make([]typeEntry, 0, len(v.Model.TypeNames))
	for _, tn := range v.Model.TypeNames {
		t := v.Model.Types[tn]
		out = append(out, typeEntry{T: tn, R: t.RelationNames, M: t.Source.Module})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=60")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) handleSchemaJSON(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	var els []any // cyElement[schemaNode], then cyElement[schemaEdge]
	for _, tn := range v.Model.TypeNames {
		t := v.Model.Types[tn]
		k := t.ByKind()
		els = append(els, cyElement[schemaNode]{Group: "nodes", Data: schemaNode{
			ID: tn, Label: tn, Relations: len(t.RelationNames), Module: t.Source.Module,
			Direct: len(k[schema.Direct]), Derived: len(k[schema.Derived]), Hybrid: len(k[schema.Hybrid]),
		}})
	}
	// Merge parallel edges of the same kind so dense models stay legible.
	type key struct{ from, to, kind string }
	var order []key
	labels := map[key][]string{}
	rels := map[key][]string{}
	for _, e := range v.Model.TypeGraph() {
		k := key{e.From, e.To, e.Kind}
		if _, ok := labels[k]; !ok {
			order = append(order, k)
		}
		labels[k] = append(labels[k], e.Label)
		if !slices.Contains(rels[k], e.Relation) {
			rels[k] = append(rels[k], e.Relation)
		}
	}
	for i, k := range order {
		els = append(els, cyElement[schemaEdge]{Group: "edges", Classes: k.kind, Data: schemaEdge{
			ID: "se" + strconv.Itoa(i), Source: k.from, Target: k.to, Kind: k.kind,
			Label: strings.Join(labels[k], "\n"), Count: len(labels[k]), Relations: rels[k],
		}})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Elements []any `json:"elements"`
	}{els})
}

// cyElement is a Cytoscape.js element (a node or an edge) with data D.
type cyElement[D any] struct {
	Group   string `json:"group"`
	Data    D      `json:"data"`
	Classes string `json:"classes,omitempty"`
}

// schemaNode is a type in the model graph (explore.js): its relations, by kind.
type schemaNode struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Relations int    `json:"relations"`
	Module    string `json:"module"`
	Direct    int    `json:"direct"`
	Derived   int    `json:"derived"`
	Hybrid    int    `json:"hybrid"`
}

// schemaEdge is the model graph's edges of one kind between two types,
// merged: Count of them, their labels one per line, and their Relations.
type schemaEdge struct {
	ID        string   `json:"id"`
	Source    string   `json:"source"`
	Target    string   `json:"target"`
	Kind      string   `json:"kind"`
	Label     string   `json:"label"`
	Count     int      `json:"count"`
	Relations []string `json:"relations"`
}
