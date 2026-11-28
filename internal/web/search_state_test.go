package web

import (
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
