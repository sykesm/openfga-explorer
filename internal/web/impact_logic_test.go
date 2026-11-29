package web

import (
	"fmt"
	"slices"
	"testing"
)

// TestCompareHolders: who loses and who gains a relation between two
// versions, sorted, with long lists cut to impactShown and counted in full.
func TestCompareHolders(t *testing.T) {
	old := map[string]bool{"user:anne": true, "user:bob": true}
	now := map[string]bool{"user:bob": true, "group:eng#member": true}
	for i := range impactShown + 5 {
		old[fmt.Sprintf("user:x%02d", i)] = true
	}
	oi, lost, gained := compareHolders("document:a", old, now)
	if oi.Object != "document:a" || lost != impactShown+6 || gained != 1 {
		t.Errorf("object %q, lost %d, gained %d", oi.Object, lost, gained)
	}
	if len(oi.Lost) != impactShown || oi.LostMore != 6 || oi.Lost[0] != "user:anne" || !slices.IsSorted(oi.Lost) {
		t.Errorf("lost %v (+%d)", oi.Lost, oi.LostMore)
	}
	if !slices.Equal(oi.Gained, []string{"group:eng#member"}) || oi.GainedMore != 0 {
		t.Errorf("gained %v (+%d)", oi.Gained, oi.GainedMore)
	}
}

// TestImpactKinds: the kinds of user asked about are those that can hold the
// relation in either version, once each.
func TestImpactKinds(t *testing.T) {
	base := templateModel(t, "model\n  schema 1.1\ntype user\ntype group\n  relations\n    define member: [user]\ntype doc\n  relations\n    define viewer: [user]\n")
	now := templateModel(t, "model\n  schema 1.1\ntype user\ntype group\n  relations\n    define member: [user]\ntype doc\n  relations\n    define viewer: [user, group#member]\n")
	if got := impactKinds(base, now, "doc", "viewer"); !slices.Equal(got, []string{"group#member", "user"}) {
		t.Errorf("kinds %v", got)
	}
	if got := impactKinds(base, now, "doc", "nope"); len(got) != 0 {
		t.Errorf("kinds for a missing relation: %v", got)
	}
}
