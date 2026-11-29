package web

import (
	"slices"
	"testing"

	"github.com/sykesm/openfga-explorer/internal/search"
)

// TestSearchResultsState: the row the typed ID gets beside the results, and
// when the results explain where IDs of the type appear, follow from the
// search (the template only switches on them).
func TestSearchResultsState(t *testing.T) {
	yes, no := true, false
	page := &search.Page{}
	for _, c := range []struct {
		name    string
		r       searchResults
		row     string
		explain bool
	}{
		{"nothing typed", searchResults{Page: page, Results: []search.Result{{ID: "a"}}}, "", false},
		{"found, not listed", searchResults{Typed: "x", Exists: &yes, Page: page, Results: []search.Result{{ID: "a"}}}, typedFound, false},
		{"found among the results", searchResults{Typed: "a", Exists: &yes, InResults: true, Page: page, Results: []search.Result{{ID: "a"}}}, "", false},
		{"missing, nothing found", searchResults{Typed: "x", Exists: &no, Page: page}, typedMissing, true},
		{"unsure", searchResults{Typed: "x", ExistsUnsure: true, Page: page}, typedUnsure, true},
		{"continued page", searchResults{Typed: "x", Exists: &no, Continued: true, Page: page}, "", false},
		{"no search", searchResults{Typed: "x", Exists: &yes, NoSearch: true}, typedFound, true},
	} {
		if got := c.r.TypedRow(); got != c.row {
			t.Errorf("%s: TypedRow = %q, want %q", c.name, got, c.row)
		}
		if got := c.r.Explain(); got != c.explain {
			t.Errorf("%s: Explain = %v, want %v", c.name, got, c.explain)
		}
	}
}

// TestIDPlaces: where a type's IDs appear in tuples, which explains an
// empty search and chooses the sides it looks on.
func TestIDPlaces(t *testing.T) {
	m := templateModel(t, `model
  schema 1.1
type user
type group
  relations
    define member: [user, user:*, group#member]
    define admin: member
type doc
  relations
    define viewer: [group#member]
`)
	obj, user := idPlaces(m, "group")
	if !slices.Equal(obj, []string{"member"}) {
		t.Errorf("group as object: %v (admin is computed, so no tuple has it)", obj)
	}
	if !slices.Equal(user, []string{"doc#viewer (as group#member)", "group#member (as group#member)"}) {
		t.Errorf("group as user: %v", user)
	}
	if obj, user := idPlaces(m, "user"); len(obj) != 0 || !slices.Contains(user, "group#member (as user:*)") {
		t.Errorf("user: as object %v, as user %v", obj, user)
	}
	if got := (searchResults{AsObject: obj, AsUser: user}).sides(); !slices.Equal(got, []string{"object", "user"}) {
		t.Errorf("sides %v", got)
	}
}
