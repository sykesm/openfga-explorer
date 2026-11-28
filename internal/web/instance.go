package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/sykesm/openfga-explorer/internal/fga"
	"github.com/sykesm/openfga-explorer/internal/schema"
	"github.com/sykesm/openfga-explorer/internal/trace"
	"github.com/sykesm/openfga-explorer/internal/tuples"
)

type edgeView struct {
	// Peer is the object at the other end ("type:id"); Via is the userset relation, if any.
	Peer      string
	Via       string
	Relation  string
	Condition string
	// Source/Target are graph node IDs (user → object), with display labels.
	Source, Target           string
	SourceLabel, TargetLabel string
}

// edgeData is an instance-graph edge as explore.js reads it (EdgeData), in
// edge lists (data-edge) and graph elements: user (source) → object
// (target), labeled with the object's relation.
type edgeData struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	Target      string `json:"target"`
	Label       string `json:"label"`
	Relation    string `json:"relation"`
	Peer        string `json:"peer,omitempty"`
	SourceLabel string `json:"sourceLabel,omitempty"`
	TargetLabel string `json:"targetLabel,omitempty"`
}

// GraphData is the edge for the instance graph. Its ID is the element ID
// the browser finds it by.
func (e edgeView) GraphData() edgeData {
	label := e.Relation
	if e.Via != "" {
		label += " ← #" + e.Via
	}
	if e.Condition != "" {
		label += " [" + e.Condition + "]"
	}
	return edgeData{
		ID: e.Source + "|" + label + "|" + e.Target, Source: e.Source, Target: e.Target, Label: label, Relation: e.Relation,
		Peer: e.Peer, SourceLabel: e.SourceLabel, TargetLabel: e.TargetLabel,
	}
}

type edgeSet struct {
	Edges []edgeView
	// N is the number of edges when known exactly, or -1 ("100+").
	N      int
	Count  string
	More   bool
	Inline bool
	Err    string
	Token  string
	// Unread is set when a limit (an expansion's read budget or time
	// limit) stopped the relation from being read: Err says which.
	Unread bool
}

// Empty reports that the relation has no edges at all.
func (e edgeSet) Empty() bool { return e.Err == "" && e.N == 0 }

type outRelation struct {
	Rel  *schema.Relation
	Deps []schema.Dependency
	edgeSet
	// Explain and Holders are set for derived relations.
	Explain *clauseView
	Holders []string
}

// clauseView is a schema.Clause annotated with what this instance actually has.
type clauseView struct {
	*schema.Clause
	Children []*clauseView
	// Here summarizes the instance's edges for this clause, e.g. "organization:acme" or "none".
	Here string
	// Empty is set when the instance has no edges for this clause, so it cannot grant anything.
	Empty bool
}

func (s *Server) annotate(c *schema.Clause, p *instancePanel) *clauseView {
	v := &clauseView{Clause: c}
	for _, ch := range c.Children {
		v.Children = append(v.Children, s.annotate(ch, p))
	}
	find := func(rel string) *outRelation {
		for _, o := range p.Out {
			if o.Rel.Name == rel {
				return o
			}
		}
		return nil
	}
	summarize := func(o *outRelation) {
		also := ""
		if o != nil && o.Rel.Kind == schema.Hybrid {
			also = "; also = " + o.Rel.DerivedExpr
		}
		defer func() {
			if v.Here != "" && also != "" {
				v.Here += also
			}
		}()
		switch {
		case o == nil:
		case o.Err != "":
			v.Here = "could not read edges"
		case o.Empty() && also != "":
			// A hybrid relation can still be granted through its computed part.
			v.Here = "no direct tuples"
		case o.Empty():
			v.Here, v.Empty = "none on this "+p.Type.Name, true
		case len(o.Edges) == 0:
			v.Here = o.Count + " edges"
		case o.Inline || len(o.Edges) <= 3:
			var names []string
			for i, e := range o.Edges {
				if i == 3 {
					names = append(names, "…")
					break
				}
				n := s.displayObject(e.Peer)
				if e.Via != "" {
					n += "#" + e.Via
				}
				names = append(names, n)
			}
			v.Here = strings.Join(names, ", ")
		default:
			v.Here = o.Count + " edges"
		}
	}
	switch c.Kind {
	case "relation":
		if o := find(c.Relation); o != nil {
			summarize(o)
		} else {
			v.Here = "computed — see " + c.Relation
		}
	case "via":
		summarize(find(c.Via))
	}
	return v
}

type inRelation struct {
	In   schema.Incoming
	User string // the user filter used (object or object#rel)
	edgeSet
}

type instancePanel struct {
	Object  string
	Type    *schema.Type
	Out     []*outRelation
	Derived []*outRelation
	In      []*inRelation
	Exists  bool
	// ExistsUnsure: no tuple was found, but not every place was checked.
	ExistsUnsure bool
	UserType     []string // types usable as ListUsers filters
	// HasIncoming is set when the type can appear as the user of tuples.
	HasIncoming bool
	// HasAccess offers "what can this access?" (admins, live queries enabled).
	HasAccess bool
	// ExpandMax: as in exploreData (the panel offers "Expand neighbors").
	ExpandMax int
}

func (s *Server) handleInstance(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	q := r.URL.Query()
	typ, id := q.Get("type"), q.Get("id")
	if obj := q.Get("object"); obj != "" {
		typ, id, _ = schema.SplitObject(obj)
	}
	t, ok := v.Model.Types[typ]
	if !ok || id == "" {
		s.fail(w, r, http.StatusBadRequest, fmt.Errorf("choose a type and an ID"))
		return
	}
	obj := typ + ":" + id
	p := &instancePanel{Object: obj, Type: t}
	ctx := r.Context()
	s.readOut(ctx, v, p)
	for _, o := range p.Derived {
		o.Explain = s.annotate(v.Model.Explain(o.Rel), p)
		o.Holders = v.Model.SubjectTypes(o.Rel)
	}
	for _, o := range p.Out {
		o.Holders = v.Model.SubjectTypes(o.Rel)
		if !o.Empty() && o.Err == "" {
			p.Exists = true
		}
	}
	p.HasIncoming = len(v.Model.IncomingFor(typ)) > 0
	p.HasAccess = s.liveAllowed(r) && len(accessSubjects(v.Model, p.Object)) > 0
	p.ExpandMax = s.expandMax(r)
	if !p.Exists {
		// Incoming edges load on demand; check existence cheaply instead.
		found, sure := s.exists(ctx, v, typ, id)
		p.Exists, p.ExistsUnsure = found, !found && !sure
	}
	seen := map[string]bool{}
	for _, e := range v.Model.TypeGraph() {
		if e.To == typ && e.Kind != "ttu" {
			k := e.From
			if e.UsersetRelation != "" {
				k += "#" + e.UsersetRelation
			}
			if !seen[k] {
				seen[k] = true
				p.UserType = append(p.UserType, k)
			}
		}
	}
	slices.Sort(p.UserType)
	v.Data = p
	s.render(w, "instance", v)
}

// readOut fills p's relations: Out (relations that accept tuples, with their
// edges, or a count when there are many) and Derived (computed; not read).
func (s *Server) readOut(ctx context.Context, v *view, p *instancePanel) {
	for _, rn := range p.Type.RelationNames {
		rel := p.Type.Relations[rn]
		o := &outRelation{Rel: rel, Deps: v.Model.Dependencies(rel)}
		if rel.Kind == schema.Derived {
			p.Derived = append(p.Derived, o)
		} else {
			p.Out = append(p.Out, o)
		}
	}
	if len(p.Out) == 0 {
		return
	}
	if bulk, ok := s.sources[0].(tuples.Bulk); ok {
		// Datastore: one query for every relation's count, one for the small edge lists.
		s.bulkOut(ctx, bulk, v.StoreID, p.Object, p)
		return
	}
	each(p.Out, 8, func(o *outRelation) {
		o.edgeSet = s.readEdges(ctx, tuples.Query{Store: v.StoreID, Dir: tuples.Out, Object: p.Object, Relation: o.Rel.Name}, p.Object)
	})
}

// readIn fills p.In: the relations whose tuples have p's object as the user,
// with their edges (or a count), leaving out the empty ones.
func (s *Server) readIn(ctx context.Context, v *view, p *instancePanel) {
	typ, _, _ := schema.SplitObject(p.Object)
	for _, in := range v.Model.IncomingFor(typ) {
		if in.Wildcard {
			continue
		}
		user := p.Object
		if in.UsersetRelation != "" {
			user += "#" + in.UsersetRelation
		}
		p.In = append(p.In, &inRelation{In: in, User: user})
	}
	each(p.In, 8, func(ir *inRelation) {
		ir.edgeSet = s.readEdges(ctx, tuples.Query{Store: v.StoreID, Dir: tuples.In, User: ir.User, Relation: ir.In.Relation, ObjectType: ir.In.ObjectType}, p.Object)
	})
	p.In = slices.DeleteFunc(p.In, func(ir *inRelation) bool { return ir.Empty() })
}

// each runs f on every item, at most limit at a time, and waits for them all.
func each[T any](items []T, limit int, f func(T)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, limit)
	for _, it := range items {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			f(it)
		})
	}
	wg.Wait()
}

// bulkOut fills every relation row of an instance panel with two queries.
func (s *Server) bulkOut(ctx context.Context, bulk tuples.Bulk, store, obj string, p *instancePanel) {
	var rels []string
	for _, o := range p.Out {
		rels = append(rels, o.Rel.Name)
	}
	// fail marks every relation not read; a limit (budget, time) says so.
	fail := func(err error) {
		for _, o := range p.Out {
			o.Err, o.Unread = err.Error(), errors.Is(err, errReadBudget) || ctx.Err() != nil
		}
	}
	if err := spendRead(ctx, 2); err != nil { // the counts, then the small relations' edges
		fail(err)
		return
	}
	counts, err := bulk.OutCounts(ctx, store, obj, rels, countCap)
	if err != nil {
		fail(err)
		return
	}
	var small []string
	for _, o := range p.Out {
		c := counts[o.Rel.Name]
		o.Count, o.N, o.More = c.String(), c.N, c.N > lowCardinality || !c.Exact
		if !c.Exact {
			o.N = -1
		}
		if c.Exact && c.N > 0 && c.N <= lowCardinality {
			small = append(small, o.Rel.Name)
		}
	}
	edges, err := bulk.OutEdges(ctx, store, obj, small)
	if err != nil {
		fail(err)
		return
	}
	for _, o := range p.Out {
		for _, k := range edges[o.Rel.Name] {
			o.Edges = append(o.Edges, s.edgeOf(tuples.Out, k, obj))
		}
		o.Inline = !o.More && len(o.Edges) == o.N
	}
}

// handleIncoming lists where an instance appears as the user of tuples. It is
// loaded on demand by the instance panel's "Incoming" tab.
func (s *Server) handleIncoming(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	obj := r.URL.Query().Get("object")
	typ, _, ok := schema.SplitObject(obj)
	if !ok {
		s.fail(w, r, http.StatusBadRequest, fmt.Errorf("invalid object %q", obj))
		return
	}
	p := &instancePanel{Object: obj, Type: v.Model.Types[typ]}
	s.readIn(r.Context(), v, p)
	v.Data = p
	s.render(w, "incoming", v)
}

// readBudgetKey carries an expansion's read budget in its request context.
type readBudgetKey struct{}

// errReadBudget says a read was not made: the expansion's budget ran out.
var errReadBudget = errors.New("not read: the expansion's read budget ran out")

// spendRead reserves n tuple-store reads from the request's read budget, if
// it has one (expansions do; panels are bounded per relation instead).
func spendRead(ctx context.Context, n int) error {
	if b, ok := ctx.Value(readBudgetKey{}).(*budget); ok && b.spend(n) != nil {
		return errReadBudget
	}
	return nil
}

// readEdges reads the first page of edges around self from the default
// source and counts them (exactly, up to countCap, when the source can).
func (s *Server) readEdges(ctx context.Context, q tuples.Query, self string) edgeSet {
	src := s.sources[0]
	q.Limit = 100
	if err := spendRead(ctx, 1); err != nil {
		return edgeSet{Err: err.Error(), Unread: true}
	}
	page, err := src.Edges(ctx, q)
	if err != nil {
		return edgeSet{Err: err.Error(), Unread: ctx.Err() != nil}
	}
	es := edgeSet{More: page.More}
	for _, k := range page.Tuples {
		es.Edges = append(es.Edges, s.edgeOf(q.Dir, k, self))
	}
	es.Count, es.N = strconv.Itoa(len(es.Edges)), len(es.Edges)
	if es.More {
		es.Count, es.N = fmt.Sprintf("%d+", len(es.Edges)), -1
		// Without budget left for the count, the relation shows as "100+".
		if spendRead(ctx, 1) == nil {
			if c, err := src.Count(ctx, q, countCap); err == nil && (c.Exact || c.N > len(es.Edges)) {
				es.Count = c.String()
				if c.Exact {
					es.N = c.N
				}
			}
		}
	}
	es.Inline = !es.More && len(es.Edges) <= lowCardinality
	return es
}

// countCap bounds exact edge counts so a huge relation costs one bounded scan.
const countCap = 10000

func (s *Server) edgeOf(dir tuples.Dir, k *openfgav1.TupleKey, self string) edgeView {
	e := edgeView{Relation: k.GetRelation(), Condition: k.GetCondition().GetName()}
	if dir == tuples.Out {
		peer, via := k.GetUser(), ""
		if i := strings.LastIndexByte(peer, '#'); i >= 0 {
			peer, via = peer[:i], peer[i+1:]
		}
		e.Peer, e.Via, e.Source, e.Target = peer, via, peer, self
	} else {
		if i := strings.LastIndexByte(k.GetUser(), '#'); i >= 0 {
			e.Via = k.GetUser()[i+1:]
		}
		e.Peer, e.Source, e.Target = k.GetObject(), self, k.GetObject()
	}
	e.SourceLabel, e.TargetLabel = s.displayObject(e.Source), s.displayObject(e.Target)
	return e
}

// ---- edge chooser ------------------------------------------------------------

type edgeChooser struct {
	Object, Relation, Dir, User, ObjectType string
	Filter                                  string
	Shown                                   []edgeView
	// Offset counts edges shown before this batch (no filter) or matches so far.
	Offset, Scanned int
	More            bool
	Err, Note       string
	NextQuery       string
	// Source is the tuple source used (chosen by configuration, not by users).
	Source tuples.Source
	// Prefixes are the normalized ID prefixes searched (datastore source).
	Prefixes []string
	Total    string
}

func (s *Server) handleEdges(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	q := r.URL.Query()
	c := &edgeChooser{Object: q.Get("object"), Relation: q.Get("relation"), Dir: q.Get("dir"), User: q.Get("user"), ObjectType: q.Get("object_type"),
		Filter: strings.TrimSpace(q.Get("filter")), Source: s.source(q.Get("source"))}
	c.Offset, _ = strconv.Atoi(q.Get("offset")) // 0 when absent or not a number
	tq := tuples.Query{Store: v.StoreID, Relation: c.Relation, Cursor: q.Get("cursor"), Limit: 100}
	if c.Dir == "in" {
		tq.Dir, tq.User, tq.ObjectType = tuples.In, c.User, c.ObjectType
	} else {
		c.Dir = "out"
		tq.Dir, tq.Object = tuples.Out, c.Object
	}
	if c.Filter != "" {
		if c.Source.FilterMode() == tuples.FilterPrefix {
			c.Prefixes = s.edgePrefixes(v.Model, tq, c.Filter)
			tq.Prefixes = c.Prefixes
			if len(tq.Prefixes) == 0 {
				c.Err = "no user type of this relation matches “" + c.Filter + "”"
			}
		} else {
			f := strings.ToLower(c.Filter)
			tq.Match = func(peer string) bool {
				return strings.Contains(strings.ToLower(peer), f) || strings.Contains(strings.ToLower(s.displayObject(peer)), f)
			}
		}
	}
	if c.Err == "" {
		page, err := c.Source.Edges(r.Context(), tq)
		if err != nil {
			c.Err = err.Error()
		} else {
			for _, k := range page.Tuples {
				c.Shown = append(c.Shown, s.edgeOf(tq.Dir, k, c.Object))
			}
			c.Scanned, c.More, c.Note = page.Scanned, page.More, page.Note
			if c.More {
				next := url.Values{"object": {c.Object}, "relation": {c.Relation}, "dir": {c.Dir}, "user": {c.User}, "object_type": {c.ObjectType},
					"cursor": {page.Cursor}, "offset": {strconv.Itoa(c.Offset + len(c.Shown))}, "filter": {c.Filter}, "source": {c.Source.Name()}}
				c.NextQuery = next.Encode()
			}
		}
		if c.Offset == 0 {
			unfiltered := tq
			unfiltered.Prefixes, unfiltered.Match = nil, nil
			if cnt, err := c.Source.Count(r.Context(), unfiltered, countCap); err == nil {
				c.Total = cnt.String()
			}
		}
	}
	v.Data = c
	s.render(w, "edges", v)
}

// edgePrefixes turns a typed filter into datastore prefixes. Out edges are
// matched on the full user ("principal:CN%3DAL"), one prefix per user type
// the relation accepts, each normalized with that type's ID rules; typing
// "type:…" restricts to that type. In edges are matched on the object ID.
func (s *Server) edgePrefixes(m *schema.Model, q tuples.Query, filter string) []string {
	if q.Dir == tuples.In {
		f := strings.TrimPrefix(filter, q.ObjectType+":")
		return []string{s.rule(q.ObjectType).Normalize(f)}
	}
	typ, _, _ := schema.SplitObject(q.Object)
	rel, ok := m.Relation(typ, q.Relation)
	if !ok {
		return nil
	}
	only, rest := "", filter
	if t, after, ok := strings.Cut(filter, ":"); ok {
		if _, known := m.Types[t]; known {
			only, rest = t, after
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, ref := range rel.DirectTypes {
		t := ref.GetType()
		if seen[t] || (only != "" && t != only) {
			continue
		}
		seen[t] = true
		out = append(out, t+":"+s.rule(t).Normalize(rest))
	}
	return out
}

// ---- ListUsers ---------------------------------------------------------------

// listUsersData is "who else has this?" (the listusers template): the users
// ListUsers returned, the first few shown and the rest behind "show more".
type listUsersData struct {
	Object, Relation, Filter string
	// Mode is "check" from the Check view (rows trace the user; Current is
	// the user already traced), else rows open the user in Explore.
	Mode, Current string
	Err           string
	Users         []string
	First, Rest   []string
	Noun          string
	// Capped: the list is as long as the server returns, so may be cut off.
	Capped bool
}

// handleListUsers answers "who else has this?" with one ListUsers call. It is
// not a live query in the AGENTS.md sense: it asks one question about one
// object, bounded by the server's own result limit, like a check.
func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err)
		return
	}
	q := r.URL.Query()
	typ, id, _ := schema.SplitObject(q.Get("object"))
	filter := q.Get("user_type")
	ft, frel, _ := strings.Cut(filter, "#")
	req := &openfgav1.ListUsersRequest{
		StoreId: v.StoreID, AuthorizationModelId: v.ModelID,
		Object:      &openfgav1.Object{Type: typ, Id: id},
		Relation:    q.Get("relation"),
		UserFilters: []*openfgav1.UserTypeFilter{{Type: ft, Relation: frel}},
	}
	d := &listUsersData{Object: q.Get("object"), Relation: q.Get("relation"), Filter: filter, Mode: q.Get("mode"), Current: q.Get("current")}
	v.Data = d
	// From the Check view, evaluate with the same context and contextual
	// tuples as the check, so conditional grants are decided the same way. A
	// bad one is reported, not dropped: listing without it would answer a
	// different question.
	if req.Context, err = trace.ParseContext(q.Get("context")); err == nil {
		req.ContextualTuples, err = parseContextual(q.Get("contextual"))
	}
	var resp *openfgav1.ListUsersResponse
	if err == nil {
		resp, err = s.fga.ListUsers(r.Context(), req)
	}
	if err != nil {
		d.Err = err.Error()
		s.render(w, "listusers", v)
		return
	}
	for _, u := range resp.GetUsers() {
		if us := userString(u); us != "" {
			d.Users = append(d.Users, us)
		}
	}
	slices.Sort(d.Users)
	n := 20
	if d.Mode == "check" {
		n = 10
	}
	d.First, d.Rest = d.Users[:min(n, len(d.Users))], d.Users[min(n, len(d.Users)):]
	d.Noun = plural(filter, len(d.Users))
	d.Capped = len(resp.GetUsers()) >= fga.ListMax
	s.render(w, "listusers", v)
}

// plural names a user type for a count: "1 user", "3 users", "2 group#member usersets".
func plural(typ string, n int) string {
	if strings.Contains(typ, "#") {
		if n == 1 {
			return typ + " userset"
		}
		return typ + " usersets"
	}
	if n == 1 {
		return typ
	}
	return typ + "s"
}
