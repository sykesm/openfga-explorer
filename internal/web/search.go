package web

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/sykesm/openfga-explorer/internal/fga"
	"github.com/sykesm/openfga-explorer/internal/schema"
	"github.com/sykesm/openfga-explorer/internal/search"
)

type pickerType struct {
	Value, Label, Hint string
	// Rels are the type's relation names, space separated, so the type
	// chooser can find types by relation (e.g. "can_approve").
	Rels string
}

// manyTypes is the number of types above which choosers get a find box.
const manyTypes = 12

// Many reports whether the picker should offer a type find box.
func (p pickerData) Many() bool { return len(p.Types) > manyTypes }

// SelectedLabel is the label of the selected type.
func (p pickerData) SelectedLabel() string {
	for _, t := range p.Types {
		if t.Value == p.Selected {
			return t.Label
		}
	}
	return p.Selected
}

type pickerData struct {
	Field string
	Types []pickerType
	// Mode is "explore" (picking loads the instance panel) or "form" (fills a field).
	Mode     string
	Value    string
	Selected string
	Required bool
}

type searchResults struct {
	Field      string
	Mode       string
	Type       string
	Suffix     string
	Typed      string
	Normalized string
	Results    []search.Result
	Page       *search.Page
	Recent     []string
	Err        string
	NoSearch   bool
	Exists     *bool
	// ExistsUnsure: the typed ID was not found, but not every place was checked.
	ExistsUnsure bool
	MoreQuery    string
	Continued    bool
	// Browse is set when listing instances without a prefix.
	Browse bool
	// InResults is set when the typed ID is one of the results (no separate row needed).
	InResults bool
	// AsObject and AsUser describe where IDs of this type appear in tuples,
	// so an empty result can be explained from the model.
	AsObject []string
	AsUser   []string
}

// Rows for the typed ID beside the results (searchResults.TypedRow).
const (
	typedFound   = "found"   // it exists and is not among the results: first
	typedMissing = "missing" // no tuple references it: last, to use anyway
	typedUnsure  = "unsure"  // not found where checked, which was not everywhere: last
)

// TypedRow is the row the typed ID gets beside the results (typedFound,
// typedMissing, typedUnsure), or "" when it needs none: nothing typed, a
// continued page, or it is one of the results.
func (r searchResults) TypedRow() string {
	switch {
	case r.Typed == "" || r.Continued:
		return ""
	case r.Exists != nil && *r.Exists && !r.InResults:
		return typedFound
	case r.Exists != nil && !*r.Exists:
		return typedMissing
	case r.ExistsUnsure:
		return typedUnsure
	}
	return ""
}

// Empty is true when the search ran and found nothing.
func (r searchResults) Empty() bool { return r.Page != nil && len(r.Results) == 0 }

// Explain is true when the results should say where IDs of the type appear
// in tuples: on a first page that found nothing, or when there is no search.
func (r searchResults) Explain() bool { return !r.Continued && (r.NoSearch || r.Empty()) }

// Places counts where the type's IDs appear in tuples, as the search lists
// them: once as an object (whatever the relations), once per relation as user.
func (r *searchResults) Places() int {
	n := len(r.AsUser)
	if len(r.AsObject) > 0 {
		n++
	}
	return n
}

// idPlaces says where IDs of a type appear in tuples, so an empty search can
// be explained from the model: as the object of its relations that tuples
// write, and as the user of other types' relations ("doc#viewer", with
// "(as group#member)" for a userset or "(as user:*)" for a wildcard).
func idPlaces(m *schema.Model, typ string) (asObject, asUser []string) {
	t := m.Types[typ]
	for _, rn := range t.RelationNames {
		if t.Relations[rn].Tupleable() {
			asObject = append(asObject, rn)
		}
	}
	for _, in := range m.IncomingFor(typ) {
		d := in.ObjectType + "#" + in.Relation
		switch {
		case in.UsersetRelation != "":
			d += " (as " + typ + "#" + in.UsersetRelation + ")"
		case in.Wildcard:
			d += " (as " + typ + ":*)"
		}
		asUser = append(asUser, d)
	}
	return asObject, asUser
}

// sides are the sides of tuples the search looks on: "object" when IDs of
// the type can be objects, "user" when they can be users.
func (r searchResults) sides() []string {
	var sides []string
	if len(r.AsObject) > 0 {
		sides = append(sides, "object")
	}
	if len(r.AsUser) > 0 {
		sides = append(sides, "user")
	}
	return sides
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request, v *view) {
	q := r.URL.Query()
	field := q.Get("field")
	sel := q.Get(field + "_type")
	typ, suffix := sel, ""
	if i := strings.IndexByte(sel, '#'); i >= 0 {
		typ, suffix = sel[:i], sel[i:]
	}
	if _, ok := v.Model.Types[typ]; !ok {
		v.Data = &searchResults{Field: field, Err: "choose a type first"}
		s.render(w, "search-results", v)
		return
	}
	typed, _ := strings.CutPrefix(q.Get(field+"_q"), typ+":")
	res := &searchResults{Field: field, Mode: q.Get("mode"), Type: typ, Suffix: suffix, Typed: typed, Normalized: s.rule(typ).Normalize(typed)}
	ctx := r.Context()
	res.AsObject, res.AsUser = idPlaces(v.Model, typ)
	if res.Normalized == "" {
		res.Recent = recentOfType(q.Get("recent"), typ)
	}
	if s.search == nil {
		res.NoSearch = true
		if res.Normalized != "" {
			s.setExists(ctx, v, res)
		}
	} else {
		// An empty prefix browses the type's instances in ID order.
		res.Browse = res.Normalized == ""
		pg, err := s.search.Search(ctx, search.Query{Store: v.StoreID, Type: typ, Prefix: res.Normalized, Limit: 25, Cursor: q.Get("cursor"), Sides: res.sides()})
		if err != nil {
			res.Err = err.Error()
		} else {
			res.Page = pg
			res.Results = pg.Results
		}
	}
	res.Continued = q.Get("cursor") != ""
	// Say whether the typed ID exists, so a typo never looks like a match.
	if res.Normalized != "" && !res.Continued && res.Exists == nil {
		for _, r := range res.Results {
			if r.ID == res.Normalized {
				res.InResults = true
			}
		}
		if res.InResults {
			res.Exists = new(true)
		} else {
			s.setExists(ctx, v, res)
		}
	}
	if res.Page != nil && !res.Page.Complete {
		mq := maps.Clone(q)
		mq.Set("cursor", res.Page.Cursor)
		res.MoreQuery = mq.Encode()
	}
	v.Data = res
	s.render(w, "search-results", v)
}

// existsReads bounds the reads exists makes: the object as an object, plus
// the object as a user in the first of the relations that accept its type.
const existsReads = 8

// exists reports whether any tuple references the object, as object or as
// user. The reads go through the walk cache, in parallel, and stop at the
// first hit. sure is false when it could not tell: more relations accept
// the type than existsReads covers, or a read failed.
func (s *Server) exists(ctx context.Context, v *view, typ, id string) (found, sure bool) {
	obj := typ + ":" + id
	keys := []*openfgav1.ReadRequestTupleKey{{Object: obj}}
	for _, in := range v.Model.IncomingFor(typ) {
		user := obj
		if in.UsersetRelation != "" {
			user += "#" + in.UsersetRelation
		}
		keys = append(keys, &openfgav1.ReadRequestTupleKey{User: user, Relation: in.Relation, Object: in.ObjectType + ":"})
	}
	sure = len(keys) <= existsReads
	keys = keys[:min(len(keys), existsReads)]
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var hit, failed atomic.Bool
	var wg sync.WaitGroup
	for _, k := range keys {
		wg.Go(func() {
			resp, err := fga.ReadPage(ctx, s.walkAPI, v.StoreID, k, 1, "", openfgav1.ConsistencyPreference_UNSPECIFIED)
			switch {
			case err != nil:
				if ctx.Err() == nil {
					failed.Store(true)
				}
			case len(resp.GetTuples()) > 0:
				hit.Store(true)
				cancel()
			}
		})
	}
	wg.Wait()
	if hit.Load() {
		return true, true
	}
	return false, sure && !failed.Load()
}

// maxRecent is the most recent objects a search lists.
const maxRecent = 10

// recentOfType picks the IDs of type typ from the browser's recent objects
// (a JSON list of "type:id", most recent first; see core.js recentObjects).
// The server keeps no record of what anyone used.
func recentOfType(raw, typ string) []string {
	var objs []string
	if raw == "" || len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &objs) != nil {
		return nil
	}
	var out []string
	for _, o := range objs {
		id, ok := strings.CutPrefix(o, typ+":")
		if !ok || id == "" || slices.Contains(out, id) {
			continue
		}
		if out = append(out, id); len(out) == maxRecent {
			break
		}
	}
	return out
}

// setExists records whether the typed ID is referenced by any tuple: Exists
// when known either way, ExistsUnsure when not found but not every place
// was checked.
func (s *Server) setExists(ctx context.Context, v *view, res *searchResults) {
	found, sure := s.exists(ctx, v, res.Type, res.Normalized)
	if found || sure {
		res.Exists = &found
	} else {
		res.ExistsUnsure = true
	}
}
