package web

import (
	"slices"
	"testing"

	"github.com/sykesm/openfga-explorer/internal/schema"
)

// TestInstancePanelsFor: the objects asked for become panels, or a reason
// they cannot.
func TestInstancePanelsFor(t *testing.T) {
	m := templateModel(t, accessPlanDSL)
	panels, err := instancePanelsFor(m, []string{"group:eng", "document:a"}, 2)
	if err != nil || len(panels) != 2 || panels[1].Object != "document:a" || panels[1].Type != m.Types["document"] {
		t.Fatalf("panels %v, %v", panels, err)
	}
	for name, objs := range map[string][]string{
		"none": nil, "too many": {"group:a", "group:b", "group:c"}, "unknown type": {"team:x"}, "not an object": {"eng"},
	} {
		if _, err := instancePanelsFor(m, objs, 2); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// TestMergeInstanceGraph: panels join into one graph. An instance a limit
// kept from being read in full is incomplete and not marked expanded; a
// read that failed is reported; and an element two panels share appears
// once, still marked expanded if either expanded it.
func TestMergeInstanceGraph(t *testing.T) {
	rel := &schema.Relation{Name: "member"}
	full := &instancePanel{Object: "group:eng", Out: []*outRelation{{Rel: rel}}, In: []*inRelation{{In: schema.Incoming{ObjectType: "doc", Relation: "viewer"}, Err: "boom"}}}
	cut := &instancePanel{Object: "group:ops", Out: []*outRelation{{Rel: rel, Unread: true}}}
	patch := func(p *instancePanel) instancePatch {
		node := func(id string, focus bool) graphElement {
			return graphElement{Group: "nodes", Data: graphData{ID: id, Focus: focus}}
		}
		if p == full {
			return instancePatch{Elements: []graphElement{node("group:eng", true), node("user:anne", false)}}
		}
		// ops sees eng as a peer (not expanded there).
		return instancePatch{Elements: []graphElement{node("group:ops", true), node("group:eng", false), node("user:anne", false)}}
	}
	g := mergeInstanceGraph([]*instancePanel{full, cut}, patch)
	if !slices.Equal(g.Objects, []string{"group:eng"}) || !slices.Equal(g.Incomplete, []string{"group:ops"}) {
		t.Errorf("objects %v, incomplete %v", g.Objects, g.Incomplete)
	}
	if !slices.Equal(g.Errors, []string{"group:eng doc#viewer: boom"}) {
		t.Errorf("errors %v", g.Errors)
	}
	focus := map[string]bool{}
	var ids []string
	for _, e := range g.Elements {
		ids = append(ids, e.Data.ID)
		focus[e.Data.ID] = e.Data.Focus
	}
	if !slices.Equal(ids, []string{"group:eng", "user:anne", "group:ops"}) {
		t.Errorf("elements %v, want each once", ids)
	}
	if !focus["group:eng"] || focus["group:ops"] {
		t.Errorf("expanded marks %v: eng (fully read) yes, ops (cut short) no", focus)
	}
}
