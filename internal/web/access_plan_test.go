package web

import (
	"slices"
	"testing"
)

const accessPlanDSL = `model
  schema 1.1
type user
type group
  relations
    define member: [user, group#member]
type folder
  relations
    define viewer: [user, group#member]
type document
  relations
    define parent: [folder]
    define owner: [user]
    define viewer: [group#member] or viewer from parent
`

// TestAccessPlan: the Access panel offers the subjects an object can be
// checked as and the types and relations each can reach, and keeps only the
// choices that still apply.
func TestAccessPlan(t *testing.T) {
	m := templateModel(t, accessPlanDSL)

	p := &accessPanel{Object: "group:eng", Subject: "group:eng#member", Type: "document", Rels: []string{"viewer", "owner"}}
	if err := p.plan(m); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Subjects, []string{"group:eng#member"}) || p.Subject != "group:eng#member" {
		t.Errorf("subjects %v, subject %q", p.Subjects, p.Subject)
	}
	var names []string
	for _, ty := range p.Types {
		names = append(names, ty.Name)
	}
	if !slices.Equal(names, []string{"document", "folder", "group"}) {
		t.Errorf("types %v", names)
	}
	// owner takes only users: a group's members cannot hold it.
	if p.Type != "document" || !slices.Equal(p.Rels, []string{"viewer"}) {
		t.Errorf("type %q, relations %v, want document and [viewer]", p.Type, p.Rels)
	}

	// A subject or type that does not apply falls back to the first, and a
	// relation the type does not have is dropped.
	p = &accessPanel{Object: "user:anne", Subject: "user:bob", Type: "nope", Rels: []string{"viewer", "member"}}
	if err := p.plan(m); err != nil {
		t.Fatal(err)
	}
	if p.Subject != "user:anne" || p.Type != "document" || !slices.Equal(p.Rels, []string{"viewer"}) {
		t.Errorf("subject %q, type %q, relations %v", p.Subject, p.Type, p.Rels)
	}

	// An object no relation accepts as its user cannot be checked.
	if err := (&accessPanel{Object: "document:x"}).plan(m); err == nil {
		t.Error("document:x can be no relation's user: want an error")
	}
}
