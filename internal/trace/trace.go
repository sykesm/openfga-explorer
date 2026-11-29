// Package trace explains OpenFGA check decisions. It re-evaluates a check by
// walking the authorization model's rewrite rules, reading the tuples behind
// each edge through the OpenFGA API, and evaluating conditions locally. Every
// relation-level step can be verified with a real Check call so divergence
// from the server is visible rather than silent.
//
// Walks are bounded by a call budget and a deadline. High-cardinality edges
// are sampled, and ListObjects is used to find (or rule out) the specific
// userset or parent edges that matter, so most traces stay small even on
// stores with billions of tuples.
package trace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/sykesm/openfga-explorer/internal/cond"
	"github.com/sykesm/openfga-explorer/internal/fga"
	"github.com/sykesm/openfga-explorer/internal/schema"
)

var errBudget = errors.New("budget exhausted")

type walker struct {
	api   fga.API
	model *schema.Model
	cond  *cond.Evaluator
	req   Request
	opt   Options
	subj  schema.Subject

	mu    sync.Mutex // guards rcache
	calls atomic.Int64
	// Calls by kind (they add up to calls), and the tuples the reads returned.
	readCalls  atomic.Int64
	checkCalls atomic.Int64
	listCalls  atomic.Int64
	tuplesRead atomic.Int64
	// Reads (and their tuples) answered by a read cache in front of the API
	// (fga.Cache), not by OpenFGA.
	cachedReads  atomic.Int64
	tuplesCached atomic.Int64
	// lookahead counts reads issued ahead of the walk (see prefetch).
	lookahead      atomic.Int64
	guidedSkips    atomic.Int64
	groupsRuledOut atomic.Int64
	deadline       time.Time
	exhaust        atomic.Bool
	rcache         map[readKey]*readEntry
	known          map[string]bool // server verdicts for object#relation, from guidance
	sem            chan struct{}   // bounds concurrent lookahead reads
	nextID         int
	memo           map[string]*Node
	subjects       map[string]*Node
	stack          map[string]bool
	steps          []Step
	relNodes       []*Node
}

// Walk evaluates a check step by step (reading tuples, following the model's
// rewrite rules) and returns its trace; Trace.Explanation puts it in words.
func Walk(ctx context.Context, api fga.API, model *schema.Model, ev *cond.Evaluator, req Request, opt Options) (*Trace, error) {
	subj, err := schema.ParseSubject(req.User)
	if err != nil {
		return nil, err
	}
	typ, _, ok := schema.SplitObject(req.Object)
	if !ok {
		return nil, fmt.Errorf("invalid object %q: expected type:id", req.Object)
	}
	if _, ok := model.Relation(typ, req.Relation); !ok {
		return nil, fmt.Errorf("type %q has no relation %q", typ, req.Relation)
	}
	if _, ok := model.Types[subj.Type]; !ok {
		return nil, fmt.Errorf("user type %q is not defined in the model", subj.Type)
	}
	def := DefaultOptions()
	if opt.MaxCalls <= 0 {
		opt.MaxCalls = def.MaxCalls
	}
	if opt.MaxDepth <= 0 {
		opt.MaxDepth = def.MaxDepth
	}
	if opt.MaxFanout <= 0 {
		opt.MaxFanout = def.MaxFanout
	}
	if opt.MaxEdges <= 0 {
		opt.MaxEdges = def.MaxEdges
	}
	if opt.ProbeLimit <= 0 {
		opt.ProbeLimit = def.ProbeLimit
	}
	if opt.Timeout <= 0 {
		opt.Timeout = def.Timeout
	}
	if opt.Verify == "" {
		opt.Verify = def.Verify
	}
	if opt.VerifyLimit <= 0 {
		opt.VerifyLimit = def.VerifyLimit
	}
	if opt.Parallel <= 0 {
		opt.Parallel = def.Parallel
	}
	if ev == nil {
		ev = cond.New(model.Conditions)
	}
	start := time.Now()
	w := &walker{
		api: api, model: model, cond: ev, req: req, opt: opt, subj: subj,
		deadline: start.Add(opt.Timeout),
		memo:     map[string]*Node{},
		subjects: map[string]*Node{},
		stack:    map[string]bool{},
		rcache:   map[readKey]*readEntry{},
		known:    map[string]bool{},
		sem:      make(chan struct{}, opt.Parallel),
	}
	ctx, cancel := context.WithDeadline(ctx, w.deadline.Add(5*time.Second))
	defer cancel()

	root := w.checkRelation(ctx, req.Object, req.Relation, 0)
	tr := &Trace{Request: req, Options: opt, Root: root}
	tr.Calls = int(w.calls.Load())
	tr.ReadCalls, tr.CheckCalls, tr.ListCalls = int(w.readCalls.Load()), int(w.checkCalls.Load()), int(w.listCalls.Load())
	tr.TuplesRead = int(w.tuplesRead.Load())
	tr.CachedReads, tr.TuplesCached = int(w.cachedReads.Load()), int(w.tuplesCached.Load())
	tr.Exhausted = w.exhaust.Load()
	tr.LookaheadUnused = w.lookaheadUnused()
	tr.VerifyCalls = w.verify(ctx, root)
	tr.Steps = w.steps
	tr.Nodes = w.nextID
	tr.GuidedSkips = int(w.guidedSkips.Load())
	tr.GroupsRuledOut = int(w.groupsRuledOut.Load())
	for _, n := range w.relNodes {
		if n.Server != nil && n.Server.Mismatch {
			tr.Mismatches++
		}
	}
	tr.Duration = time.Since(start)
	return tr, nil
}

func (w *walker) node(kind Kind, label string) *Node {
	w.nextID++
	return &Node{ID: w.nextID, Kind: kind, Label: label}
}

func (w *walker) step(s Step) { w.steps = append(w.steps, s) }

func (w *walker) budget() error {
	if int(w.calls.Load()) >= w.opt.MaxCalls || time.Now().After(w.deadline) {
		w.exhaust.Store(true)
		return errBudget
	}
	return nil
}

func (w *walker) checkRelation(ctx context.Context, object, relation string, depth int) *Node {
	key := object + "#" + relation
	if w.stack[key] {
		n := w.node(KindCycle, key)
		n.Object, n.Relation = object, relation
		n.Outcome = Denied
		n.Reason = "cycle: " + key + " is already being evaluated on this path, so this branch cannot grant access"
		w.step(Step{Phase: Enter, Node: n.ID})
		w.step(Step{Phase: Exit, Node: n.ID, Outcome: n.Outcome})
		return n
	}
	if n, ok := w.memo[key]; ok {
		w.step(Step{Phase: Revisit, Node: n.ID, Outcome: n.Outcome})
		return n
	}
	n := w.node(KindRelation, key)
	n.Object, n.Relation = object, relation
	w.memo[key] = n
	if w.opt.Progress != nil {
		w.opt.Progress(Progress{Calls: int(w.calls.Load()), Current: key})
	}
	w.prefetch(ctx, w.plannedReads(object, relation))
	w.relNodes = append(w.relNodes, n)
	w.step(Step{Phase: Enter, Node: n.ID})
	defer func() { w.step(Step{Phase: Exit, Node: n.ID, Outcome: n.Outcome}) }()

	typ, _, _ := schema.SplitObject(object)
	rel, ok := w.model.Relation(typ, relation)
	if !ok {
		n.Outcome, n.Reason = Errored, fmt.Sprintf("type %s has no relation %s", typ, relation)
		return n
	}
	n.Expr = rel.Expr
	if w.subj.Relation != "" && w.subj.Type+":"+w.subj.ID == object && w.subj.Relation == relation {
		n.Outcome, n.Reason = Allowed, "the user is this userset"
		return n
	}
	if depth >= w.opt.MaxDepth {
		n.Outcome, n.Reason = Unknown, fmt.Sprintf("maximum resolution depth (%d) reached", w.opt.MaxDepth)
		return n
	}
	if w.budget() != nil {
		n.Outcome, n.Reason = Unknown, "walk budget exhausted before this relation was evaluated"
		return n
	}
	w.stack[key] = true
	defer delete(w.stack, key)

	switch v := rel.Rewrite.GetUserset().(type) {
	case *openfgav1.Userset_Union:
		n.Op = KindUnion
		n.Outcome, n.Reason = w.set(ctx, n, object, rel, v.Union.GetChild(), unionRule, depth)
	case *openfgav1.Userset_Intersection:
		n.Op = KindIntersection
		n.Outcome, n.Reason = w.set(ctx, n, object, rel, v.Intersection.GetChild(), intersectionRule, depth)
	case *openfgav1.Userset_Difference:
		n.Op = KindExclusion
		n.Outcome, n.Reason = w.difference(ctx, n, object, rel, v.Difference, depth)
	default:
		child, label := w.eval(ctx, object, rel, rel.Rewrite, depth)
		if child.Kind == KindDirect {
			// A relation defined only by type restrictions: fold the direct node
			// into the relation so its tuples hang off the relation itself.
			n.Children, n.Notes, n.Truncated = child.Children, child.Notes, child.Truncated
			n.Outcome, n.Reason = child.Outcome, child.Reason
			for i := range w.steps {
				if w.steps[i].Node == child.ID && w.steps[i].Phase != Traverse {
					w.steps[i].Node = n.ID
				}
				if w.steps[i].From == child.ID {
					w.steps[i].From = n.ID
				}
			}
			return n
		}
		w.link(n, &Link{Label: label, Node: child, Outcome: child.Outcome})
		n.Outcome, n.Reason = child.Outcome, child.Reason
	}
	return n
}

func (w *walker) link(parent *Node, l *Link) {
	parent.Children = append(parent.Children, l)
	if l.Outcome != Skipped && l.Node != nil {
		w.step(Step{Phase: Traverse, From: parent.ID, Node: l.Node.ID, Outcome: l.Outcome})
	}
}

// eval evaluates a rewrite node and returns the child node plus a link label.
func (w *walker) eval(ctx context.Context, object string, rel *schema.Relation, u *openfgav1.Userset, depth int) (*Node, string) {
	switch v := u.GetUserset().(type) {
	case *openfgav1.Userset_This:
		return w.direct(ctx, object, rel, depth), "direct"
	case *openfgav1.Userset_ComputedUserset:
		return w.checkRelation(ctx, object, v.ComputedUserset.GetRelation(), depth+1), "computed"
	case *openfgav1.Userset_TupleToUserset:
		return w.ttu(ctx, object, rel, v.TupleToUserset, depth), "from " + v.TupleToUserset.GetTupleset().GetRelation()
	case *openfgav1.Userset_Union:
		n := w.opNode(KindUnion, object, rel, u)
		n.Outcome, n.Reason = w.set(ctx, n, object, rel, v.Union.GetChild(), unionRule, depth)
		w.step(Step{Phase: Exit, Node: n.ID, Outcome: n.Outcome})
		return n, "or"
	case *openfgav1.Userset_Intersection:
		n := w.opNode(KindIntersection, object, rel, u)
		n.Outcome, n.Reason = w.set(ctx, n, object, rel, v.Intersection.GetChild(), intersectionRule, depth)
		w.step(Step{Phase: Exit, Node: n.ID, Outcome: n.Outcome})
		return n, "and"
	case *openfgav1.Userset_Difference:
		n := w.opNode(KindExclusion, object, rel, u)
		n.Outcome, n.Reason = w.difference(ctx, n, object, rel, v.Difference, depth)
		w.step(Step{Phase: Exit, Node: n.ID, Outcome: n.Outcome})
		return n, "but not"
	}
	n := w.node(KindRelation, "?")
	n.Outcome, n.Reason = Errored, "unsupported rewrite"
	return n, "?"
}

func (w *walker) opNode(kind Kind, object string, rel *schema.Relation, u *openfgav1.Userset) *Node {
	n := w.node(kind, kind.Symbol()+" "+kind.Word())
	n.Object, n.Relation = object, rel.Name
	n.Expr = schema.RenderRewrite(u, rel.DirectTypes)
	w.step(Step{Phase: Enter, Node: n.ID})
	return n
}

// skipped records a branch that was not evaluated. g, when set, is what the
// server's Check said about it during guided evaluation.
func (w *walker) skipped(object string, rel *schema.Relation, u *openfgav1.Userset, why string, g *guess) *Link {
	n := w.node(KindSkipped, schema.RenderRewrite(u, rel.DirectTypes))
	n.Object, n.Relation = object, rel.Name
	n.Outcome, n.Reason = Skipped, why
	if g != nil {
		n.Checked = g.checks
		if g.known {
			if g.allowed {
				n.Hint = Allowed
				n.Reason += " · the server's Check says this branch would also grant access"
			} else {
				n.Hint = Denied
				n.Reason += " · the server's Check says this branch does not hold"
			}
		}
	}
	return &Link{Label: "not evaluated", Node: n, Outcome: Skipped}
}

func guessAt(gs []guess, i int) *guess {
	if i < len(gs) {
		return &gs[i]
	}
	return nil
}

func branchName(u *openfgav1.Userset, rel *schema.Relation) string {
	if _, ok := u.GetUserset().(*openfgav1.Userset_This); ok {
		return "direct tuples"
	}
	return schema.RenderRewrite(u, rel.DirectTypes)
}

func combineUndecided(outs []Outcome) Outcome {
	if slices.Contains(outs, Unknown) {
		return Unknown
	}
	if slices.Contains(outs, Errored) {
		return Errored
	}
	return Denied
}

// setRule is what distinguishes "or" from "and": the branch outcome that
// settles the whole set (one granting branch settles an "or"; one failing
// branch settles an "and"), and how to word the result.
type setRule struct {
	// settles is the branch outcome that decides the set; the set's outcome
	// is then the same.
	settles Outcome
	// guidedWhy explains branches skipped after the server pointed at a
	// settling branch (%s is that branch).
	guidedWhy string
	// earlierWhy explains branches skipped after one settled the set.
	earlierWhy string
	// settledWhy prefixes the settling branches' names.
	settledWhy string
	// unsettledWhy is the reason when every branch was evaluated and none
	// settled the set.
	unsettledWhy string
}

var (
	unionRule = setRule{
		settles:      Allowed,
		guidedWhy:    "not needed: %s grants access (the server's Check confirmed which branch grants)",
		earlierWhy:   "an earlier branch already granted access",
		settledWhy:   "granted by ",
		unsettledWhy: "no branch of the union grants access",
	}
	intersectionRule = setRule{
		settles:      Denied,
		guidedWhy:    "not needed: %s does not hold, so the intersection cannot (the server's Check confirmed it)",
		earlierWhy:   "an earlier branch of the intersection already failed",
		settledWhy:   "blocked: intersection requires ",
		unsettledWhy: "every branch of the intersection is satisfied",
	}
)

// set evaluates the branches of an "or" or "and". It stops at the first
// branch that settles the set (unless walking all paths), trying first a
// branch the server's Check says settles it. Links are attached in model
// order.
func (w *walker) set(ctx context.Context, n *Node, object string, rel *schema.Relation, children []*openfgav1.Userset, rule setRule, depth int) (Outcome, string) {
	links := make([]*Link, len(children))
	outs := make([]Outcome, len(children))
	var settling []string
	eval := func(i int) Outcome {
		child, label := w.eval(ctx, object, rel, children[i], depth)
		l := &Link{Label: label, Node: child, Outcome: child.Outcome}
		if child.Outcome == rule.settles {
			settling = append(settling, branchName(children[i], rel))
			// A failing branch of an "and" is what blocks it.
			l.Blocking = rule.settles == Denied
		}
		links[i] = l
		w.traverse(n, l)
		outs[i] = child.Outcome
		return child.Outcome
	}
	first := -1
	var gs []guess
	if !w.opt.AllPaths && !w.opt.Unguided && len(children) > 1 {
		gs = w.guide(ctx, object, children)
		for i, g := range gs {
			if g.known && g.allowed == (rule.settles == Allowed) {
				first = i
				break
			}
		}
	}
	if first >= 0 && eval(first) == rule.settles {
		why := fmt.Sprintf(rule.guidedWhy, branchName(children[first], rel))
		for i, c := range children {
			if i != first {
				links[i] = w.skipped(object, rel, c, why, guessAt(gs, i))
				w.guidedSkips.Add(1)
			}
		}
	} else {
		for i, c := range children {
			if i == first {
				continue
			}
			if len(settling) > 0 && !w.opt.AllPaths {
				links[i] = w.skipped(object, rel, c, rule.earlierWhy, guessAt(gs, i))
				continue
			}
			eval(i)
		}
	}
	n.Children = append(n.Children, links...)
	if len(settling) > 0 {
		return rule.settles, rule.settledWhy + strings.Join(settling, ", ")
	}
	var evaluated []Outcome
	for i, l := range links {
		if l.Outcome != Skipped {
			evaluated = append(evaluated, outs[i])
		}
	}
	// Nothing settled the set: it holds the other outcome only if every
	// branch was decided.
	if o := combineUndecided(evaluated); o == Unknown || o == Errored {
		return o, "at least one branch could not be decided"
	}
	if rule.settles == Allowed {
		return Denied, rule.unsettledWhy
	}
	return Allowed, rule.unsettledWhy
}

// traverse records the animation step for a link without attaching it
// (set attaches links in model order after evaluating).
func (w *walker) traverse(parent *Node, l *Link) {
	if l.Outcome != Skipped && l.Node != nil {
		w.step(Step{Phase: Traverse, From: parent.ID, Node: l.Node.ID, Outcome: l.Outcome})
	}
}

// guess is a server-decided verdict for one rewrite branch.
type guess struct {
	known, allowed bool
	checks         []BranchCheck
}

// guide asks the server which branches of an "or"/"and" hold, with one
// BatchCheck. Computed relations map to one check; "X from Y" maps to X on
// each Y object (read from the tuples, usually already cached). Direct and
// nested branches stay unknown.
func (w *walker) guide(ctx context.Context, object string, children []*openfgav1.Userset) []guess {
	out := make([]guess, len(children))
	subs := make([][]string, len(children)) // object#relation keys per branch
	partial := make([]bool, len(children))  // TTU edges beyond the fanout limit
	var all []string
	for i, c := range children {
		switch v := c.GetUserset().(type) {
		case *openfgav1.Userset_ComputedUserset:
			subs[i] = []string{object + "#" + v.ComputedUserset.GetRelation()}
		case *openfgav1.Userset_TupleToUserset:
			target := v.TupleToUserset.GetComputedUserset().GetRelation()
			recs, next, err := w.read(ctx, object, v.TupleToUserset.GetTupleset().GetRelation(), "", "")
			if err != nil {
				continue
			}
			for _, r := range recs {
				if len(subs[i]) >= w.opt.MaxFanout {
					partial[i] = true
					break
				}
				typ, _, _ := schema.SplitObject(r.key.GetUser())
				if _, ok := w.model.Relation(typ, target); ok && r.key.GetCondition() == nil {
					subs[i] = append(subs[i], r.key.GetUser()+"#"+target)
				} else if r.key.GetCondition() != nil {
					partial[i] = true // conditional parent edges: let the walk decide
				}
			}
			if next != "" {
				partial[i] = true
			}
			if len(subs[i]) == 0 && !partial[i] {
				out[i] = guess{known: true, allowed: false} // no parents at all
			}
		}
		all = append(all, subs[i]...)
	}
	verdicts := w.serverChecks(ctx, all)
	for i := range children {
		for _, k := range subs[i] {
			v, ok := verdicts[k]
			j := strings.LastIndexByte(k, '#')
			out[i].checks = append(out[i].checks, BranchCheck{Object: k[:j], Relation: k[j+1:], Known: ok, Allowed: v})
		}
		if len(subs[i]) == 0 {
			continue
		}
		known, granted := true, false
		for _, k := range subs[i] {
			v, ok := verdicts[k]
			if !ok {
				known = false
				continue
			}
			granted = granted || v
		}
		switch {
		case granted:
			out[i].known, out[i].allowed = true, true
		case known && !partial[i]:
			out[i].known, out[i].allowed = true, false
		}
	}
	return out
}

func (w *walker) difference(ctx context.Context, n *Node, object string, rel *schema.Relation, d *openfgav1.Difference, depth int) (Outcome, string) {
	base, label := w.eval(ctx, object, rel, d.GetBase(), depth)
	bl := &Link{Label: label, Role: "base", Node: base, Outcome: base.Outcome}
	w.link(n, bl)
	if base.Outcome == Denied && !w.opt.AllPaths {
		bl.Blocking = true
		l := w.skipped(object, rel, d.GetSubtract(), "the base of the exclusion is not satisfied", nil)
		l.Role = "subtract"
		w.link(n, l)
		return Denied, "blocked: base " + schema.RenderRewrite(d.GetBase(), rel.DirectTypes) + " is not satisfied"
	}
	sub, slabel := w.eval(ctx, object, rel, d.GetSubtract(), depth)
	sl := &Link{Label: "but not " + slabel, Role: "subtract", Node: sub, Outcome: sub.Outcome}
	w.link(n, sl)
	switch {
	case base.Outcome == Denied:
		bl.Blocking = true
		return Denied, "blocked: base " + schema.RenderRewrite(d.GetBase(), rel.DirectTypes) + " is not satisfied"
	case sub.Outcome == Allowed:
		sl.Blocking = true
		return Denied, "blocked: excluded by \"but not " + schema.RenderRewrite(d.GetSubtract(), rel.DirectTypes) + "\""
	case base.Outcome == Allowed && sub.Outcome == Denied:
		return Allowed, "base is satisfied and the exclusion does not apply"
	}
	return combineUndecided([]Outcome{base.Outcome, sub.Outcome}), "base or exclusion could not be decided"
}

func (w *walker) subjectNode(user string) *Node {
	if n, ok := w.subjects[user]; ok {
		return n
	}
	n := w.node(KindSubject, user)
	n.Outcome = Allowed
	w.subjects[user] = n
	return n
}

// tupleLink builds a link for a tuple, evaluating its condition. ok reports
// whether the tuple can be traversed.
func (w *walker) tupleLink(r record, label string) (*Link, bool) {
	k := r.key
	l := &Link{Label: label, Tuple: &Tuple{User: k.GetUser(), Relation: k.GetRelation(), Object: k.GetObject(), Contextual: r.contextual}}
	if c := k.GetCondition(); c != nil && c.GetName() != "" {
		l.Tuple.Condition = c.GetName()
		l.Cond = w.cond.Evaluate(c.GetName(), c.GetContext(), w.req.Context)
		switch l.Cond.Status {
		case cond.Met:
		case cond.NotMet:
			l.Outcome, l.Blocking = Denied, true
			return l, false
		default:
			l.Outcome, l.Blocking = Errored, true
			return l, false
		}
	}
	return l, true
}

func (w *walker) blockedNode(l *Link) *Node {
	n := w.node(KindBlocked, l.Tuple.User)
	n.Outcome = l.Outcome
	if l.Cond != nil {
		n.Reason = "condition " + l.Cond.Summary()
	}
	return n
}

func refAcceptsSubject(ref *openfgav1.RelationReference, s schema.Subject) bool {
	if ref.GetType() != s.Type {
		return false
	}
	switch {
	case s.Relation != "":
		return ref.GetRelation() == s.Relation
	case s.IsWildcard():
		return ref.GetWildcard() != nil
	default:
		return ref.GetRelation() == "" && ref.GetWildcard() == nil
	}
}

// directWalk is one evaluation of a relation's direct tuples (walker.direct):
// the node the tuples hang from, and whether one grants access (found) or
// some could not be read or decided (undecided).
type directWalk struct {
	n                *Node
	object, user     string
	rel              *schema.Relation
	found, undecided bool
}

// fail records that some of the direct edges could not be read.
func (d *directWalk) fail(err error) {
	d.undecided = true
	d.n.Incomplete = "some edges could not be read: " + err.Error()
	if errors.Is(err, errBudget) {
		d.n.Notes = append(d.n.Notes, "budget exhausted")
	} else {
		d.n.Notes = append(d.n.Notes, "read failed: "+err.Error())
	}
}

// direct evaluates a relation's direct type restrictions: a tuple naming the
// user exactly, then a public wildcard tuple, then userset tuples
// (type#relation) that may contain the user. A short-circuiting walk stops
// at the first grant.
func (w *walker) direct(ctx context.Context, object string, rel *schema.Relation, depth int) *Node {
	n := w.node(KindDirect, "direct "+schema.RenderRefs(rel.DirectTypes))
	n.Object, n.Relation = object, rel.Name
	w.step(Step{Phase: Enter, Node: n.ID})
	defer func() { w.step(Step{Phase: Exit, Node: n.ID, Outcome: n.Outcome}) }()

	d := &directWalk{n: n, object: object, user: w.subj.String(), rel: rel}
	w.directExact(ctx, d)
	if (!d.found || w.opt.AllPaths) && w.subj.Relation == "" && !w.subj.IsWildcard() {
		w.directWildcard(ctx, d)
	}
	if usersets := usersetRefs(rel); len(usersets) > 0 && (!d.found || w.opt.AllPaths) {
		w.directUsersets(ctx, d, usersets, depth)
	}
	settleDirect(n, d.found, d.undecided || anyUndecided(n.Children))
	return n
}

// directExact looks for a tuple naming the user exactly, when the type
// restrictions allow the user directly.
func (w *walker) directExact(ctx context.Context, d *directWalk) {
	n := d.n
	exact := false
	for _, ref := range d.rel.DirectTypes {
		if refAcceptsSubject(ref, w.subj) {
			exact = true
		}
	}
	if !exact {
		n.Notes = append(n.Notes, fmt.Sprintf("type restrictions do not allow %s directly", w.subjectTypeLabel()))
		return
	}
	recs, _, err := w.read(ctx, d.object, d.rel.Name, d.user, "")
	if err != nil {
		d.fail(err)
	}
	for _, r := range recs {
		l, ok := w.tupleLink(r, d.rel.Name)
		if ok {
			l.Node, l.Outcome = w.subjectNode(d.user), Allowed
			d.found = true
		} else {
			l.Node = w.blockedNode(l)
		}
		w.link(n, l)
	}
	if err == nil && len(recs) == 0 {
		n.Notes = append(n.Notes, fmt.Sprintf("no tuple %s#%s@%s", d.object, d.rel.Name, d.user))
	}
}

// directWildcard looks for a public wildcard tuple (type:*) of the user's
// type, when the type restrictions allow one.
func (w *walker) directWildcard(ctx context.Context, d *directWalk) {
	n := d.n
	for _, ref := range d.rel.DirectTypes {
		if ref.GetType() != w.subj.Type || ref.GetWildcard() == nil {
			continue
		}
		wc := w.subj.Type + ":*"
		recs, _, err := w.read(ctx, d.object, d.rel.Name, wc, "")
		if err != nil {
			d.fail(err)
			return
		}
		for _, r := range recs {
			l, ok := w.tupleLink(r, d.rel.Name+" (public)")
			if ok {
				l.Node, l.Outcome = w.subjectNode(wc), Allowed
				d.found = true
			} else {
				l.Node = w.blockedNode(l)
			}
			w.link(n, l)
		}
		if len(recs) == 0 {
			n.Notes = append(n.Notes, "no wildcard tuple "+wc)
		}
		return
	}
}

// usersetRefs are the relation's userset type restrictions (type#relation),
// once each.
func usersetRefs(rel *schema.Relation) []*openfgav1.RelationReference {
	var usersets []*openfgav1.RelationReference
	seen := map[string]bool{}
	for _, ref := range rel.DirectTypes {
		k := ref.GetType() + "#" + ref.GetRelation()
		if ref.GetRelation() != "" && !seen[k] {
			seen[k] = true
			usersets = append(usersets, ref)
		}
	}
	return usersets
}

// usersetEdges keeps the tuples whose user is a userset the restrictions
// accept (other than the user itself).
func usersetEdges(recs []record, usersets []*openfgav1.RelationReference, user string) []record {
	accepted := map[string]bool{}
	for _, ref := range usersets {
		accepted[ref.GetType()+"#"+ref.GetRelation()] = true
	}
	var edges []record
	for _, r := range recs {
		u := r.key.GetUser()
		s, err := schema.ParseSubject(u)
		if err != nil || s.Relation == "" || !accepted[s.Type+"#"+s.Relation] || u == user {
			continue
		}
		edges = append(edges, r)
	}
	return edges
}

// directUsersets walks the userset tuples (type#relation), which may contain
// the user, up to the fan-out limit; past it, a probe looks for the user
// among the rest.
func (w *walker) directUsersets(ctx context.Context, d *directWalk, usersets []*openfgav1.RelationReference, depth int) {
	n := d.n
	recs, more, err := w.readAll(ctx, d.object, d.rel.Name)
	if err != nil {
		d.fail(err)
	}
	edges := usersetEdges(recs, usersets, d.user)
	ruledOut := w.guideUsersets(ctx, edges)
	w.prefetchUsersets(ctx, edges, ruledOut)
	examined := map[string]bool{}
	evaluated, ruled := 0, 0
	for _, r := range edges {
		if d.found && !w.opt.AllPaths {
			break
		}
		if evaluated >= w.opt.MaxFanout {
			break
		}
		evaluated++
		examined[r.key.GetUser()] = true
		if ruledOut[r.key.GetUser()] {
			w.link(n, w.ruledOutEdge(r))
			ruled++
			continue
		}
		if w.evalUsersetEdge(ctx, n, r, false, depth) {
			d.found = true
		}
	}
	if ruled > 0 {
		w.groupsRuledOut.Add(int64(ruled))
		n.Notes = append(n.Notes, fmt.Sprintf("%d group-style edge(s) not walked: the server's Check says the user is not in them", ruled))
	}
	truncated := more || evaluated < len(edges)
	settled := d.found && !w.opt.AllPaths // a grant ends a short-circuiting walk
	if truncated && !settled {
		n.Truncated = &Truncation{Examined: evaluated, Found: len(edges), Read: len(recs), More: more, What: "userset", Object: d.object, Relation: d.rel.Name}
		var targets []probeTarget
		for _, ref := range usersets {
			targets = append(targets, probeTarget{typ: ref.GetType(), relation: ref.GetRelation(), suffix: "#" + ref.GetRelation()})
		}
		var stillUndecided bool
		d.found, stillUndecided = w.probeRest(ctx, n, d.object, d.rel.Name, targets, examined, d.found, func(r record) bool {
			return w.evalUsersetEdge(ctx, n, r, true, depth)
		})
		d.undecided = d.undecided || stillUndecided
	}
	if len(edges) == 0 && err == nil && !more {
		n.Notes = append(n.Notes, "no userset tuples")
	}
}

// guideUsersets (guided walks only) asks the server, in one BatchCheck,
// which userset edges contain the user (which groups the user is a member
// of, however deeply nested), so only those are walked; it returns the rest
// as ruled out, and puts the edges that hold first. Without it, proving
// membership in a large group tree walks the whole tree. Conditional edges
// are always walked.
func (w *walker) guideUsersets(ctx context.Context, edges []record) map[string]bool {
	ruledOut := map[string]bool{}
	if w.opt.AllPaths || w.opt.Unguided || len(edges) <= 1 {
		return ruledOut
	}
	var keys []string
	for i, r := range edges {
		if i >= w.opt.MaxFanout {
			break
		}
		if r.key.GetCondition() == nil {
			keys = append(keys, r.key.GetUser()) // "group:eng#member" is object#relation
		}
	}
	holds := w.serverChecks(ctx, keys)
	for _, k := range keys {
		if v, ok := holds[k]; ok && !v {
			ruledOut[k] = true
		}
	}
	first := func(r record) int {
		if holds[r.key.GetUser()] {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(edges, func(a, b record) int { return cmp.Compare(first(a), first(b)) })
	return ruledOut
}

// prefetchUsersets starts, in parallel, the reads the userset edges that will
// be walked are going to need.
func (w *walker) prefetchUsersets(ctx context.Context, edges []record, ruledOut map[string]bool) {
	var ahead []readKey
	for i, r := range edges {
		if i >= w.opt.MaxFanout {
			break
		}
		if ruledOut[r.key.GetUser()] {
			continue
		}
		if sub, err := schema.ParseSubject(r.key.GetUser()); err == nil {
			ahead = append(ahead, w.plannedReads(sub.Type+":"+sub.ID, sub.Relation)...)
		}
	}
	w.prefetch(ctx, ahead)
}

// settleDirect gives the direct node its outcome: allowed when a tuple
// grants access; unknown (or errored, when a condition could not be
// evaluated) when not every edge could be examined; denied otherwise, with
// the notes saying what was looked for.
func settleDirect(n *Node, found, undecided bool) {
	switch {
	case found:
		n.Outcome, n.Reason = Allowed, "a direct tuple grants access"
	case undecided:
		n.Outcome, n.Reason = Unknown, "not every direct edge could be examined"
		for _, l := range n.Children {
			if l.Outcome == Errored && l.Cond != nil {
				n.Outcome, n.Reason = Errored, "condition could not be evaluated: "+l.Cond.Summary()
			}
		}
	default:
		n.Outcome, n.Reason = Denied, "no direct tuple grants access ("+strings.Join(n.Notes, "; ")+")"
	}
}

func (w *walker) subjectTypeLabel() string {
	if w.subj.Relation != "" {
		return w.subj.Type + "#" + w.subj.Relation
	}
	return w.subj.Type
}

func usersetLabel(r record) string {
	label := r.key.GetRelation()
	if s, err := schema.ParseSubject(r.key.GetUser()); err == nil && s.Relation != "" {
		label += " via #" + s.Relation
	}
	return label
}

// ruledOutEdge records a userset edge that guided evaluation did not walk
// because the server's Check says the user does not hold the userset
// (e.g. is not a member of that group).
func (w *walker) ruledOutEdge(r record) *Link {
	l, _ := w.tupleLink(r, usersetLabel(r)) // unconditional: always ok
	s, _ := schema.ParseSubject(r.key.GetUser())
	obj := s.Type + ":" + s.ID
	n := w.node(KindSkipped, r.key.GetUser())
	n.Object, n.Relation = obj, s.Relation
	n.Outcome, n.Hint = Skipped, Denied
	n.Reason = fmt.Sprintf("not evaluated: the server's Check says %s is not %s of %s", w.req.User, s.Relation, obj)
	n.Checked = []BranchCheck{{Object: obj, Relation: s.Relation, Known: true, Allowed: false}}
	l.Label, l.Node, l.Outcome = "not evaluated", n, Skipped
	return l
}

// evalUsersetEdge walks a userset edge (object#relation@group:eng#member)
// into the userset (member of group:eng).
func (w *walker) evalUsersetEdge(ctx context.Context, n *Node, r record, probe bool, depth int) bool {
	s, _ := schema.ParseSubject(r.key.GetUser())
	return w.walkEdge(ctx, n, r, usersetLabel(r), s.Type+":"+s.ID, s.Relation, probe, depth)
}

// walkEdge links tuple r under n and, when its condition allows, walks on
// to relation on object. It reports whether that grants access.
func (w *walker) walkEdge(ctx context.Context, n *Node, r record, label, object, relation string, probe bool, depth int) bool {
	l, ok := w.tupleLink(r, label)
	l.Probe = probe
	if !ok {
		l.Node = w.blockedNode(l)
		w.link(n, l)
		return false
	}
	child := w.checkRelation(ctx, object, relation, depth+1)
	l.Node, l.Outcome = child, child.Outcome
	w.link(n, l)
	return child.Outcome == Allowed
}

// probeTarget is one kind of object the user may hold relation on: probe
// lists them with ListObjects, and looks up each one as the user of a tuple
// (with suffix appended, e.g. "#member" for a userset edge).
type probeTarget struct{ typ, relation, suffix string }

// probe finds the edges that can matter when there are too many to examine:
// ListObjects returns the objects (e.g. groups) the user holds the target
// relation on, and each candidate is looked up with an exact read of
// object#relation and walked with edge. resolved reports whether the probe
// proved that no unexamined edge grants access.
func (w *walker) probe(ctx context.Context, n *Node, object, relation string, targets []probeTarget, examined map[string]bool, edge func(record) bool) (resolved, found bool) {
	resolved = true
	for _, t := range targets {
		cands, complete, err := w.listObjects(ctx, t.typ, t.relation)
		if err != nil {
			n.Notes = append(n.Notes, fmt.Sprintf("probe %s#%s failed: %v", t.typ, t.relation, err))
			resolved = false
			continue
		}
		var ahead []readKey
		for i, c := range cands {
			if i >= w.opt.ProbeLimit {
				break
			}
			if u := c + t.suffix; !examined[u] {
				ahead = append(ahead, readKey{object, relation, u, ""})
			}
		}
		w.prefetch(ctx, ahead)
		looked := 0
		for _, c := range cands {
			u := c + t.suffix
			if examined[u] {
				continue
			}
			if looked >= w.opt.ProbeLimit {
				resolved = false
				break
			}
			looked++
			recs, _, err := w.read(ctx, object, relation, u, "")
			if err != nil {
				resolved = false
				break
			}
			examined[u] = true
			for _, r := range recs {
				if edge(r) {
					found = true
				}
			}
			if found && !w.opt.AllPaths {
				break
			}
		}
		if !complete {
			resolved = false
		}
		n.Notes = append(n.Notes, fmt.Sprintf("probe: user is %s of %d %s object(s); %d looked up", t.relation, len(cands), t.typ, looked))
		if found && !w.opt.AllPaths {
			return true, true
		}
	}
	return resolved, found
}

// probeRest probes for the edges a truncated node (n.Truncated set) did not
// examine, and marks the node incomplete when the probe cannot rule them
// out. It returns whether access is found (found, or a probe found it) and
// whether the node is left undecided.
func (w *walker) probeRest(ctx context.Context, n *Node, object, relation string, targets []probeTarget, examined map[string]bool, found bool, edge func(record) bool) (bool, bool) {
	resolved, ok := w.probe(ctx, n, object, relation, targets, examined, edge)
	found = found || ok
	if resolved {
		return found, false
	}
	n.Incomplete = n.Truncated.Summary() + "; the remaining edges could not all be ruled out"
	return found, !found
}

// anyUndecided reports whether any link could not be decided.
func anyUndecided(links []*Link) bool {
	return slices.ContainsFunc(links, func(l *Link) bool { return l.Outcome == Unknown || l.Outcome == Errored })
}

// listObjects lists objects of a type the user has a relation with. complete
// is false when the result may have been capped by the server.
func (w *walker) listObjects(ctx context.Context, typ, relation string) ([]string, bool, error) {
	if err := w.budget(); err != nil {
		return nil, false, err
	}
	w.calls.Add(1)
	w.listCalls.Add(1)
	req := &openfgav1.ListObjectsRequest{
		StoreId: w.req.Store, AuthorizationModelId: w.req.Model,
		Type: typ, Relation: relation, User: w.req.User,
		Context: w.req.Context, Consistency: w.req.Consistency,
	}
	req.ContextualTuples = w.contextual()
	resp, err := w.api.ListObjects(ctx, req)
	if err != nil {
		return nil, false, err
	}
	objs := resp.GetObjects()
	return objs, len(objs) < fga.ListMax, nil
}

func (w *walker) ttu(ctx context.Context, object string, rel *schema.Relation, t *openfgav1.TupleToUserset, depth int) *Node {
	tupleset := t.GetTupleset().GetRelation()
	target := t.GetComputedUserset().GetRelation()
	n := w.node(KindTTU, target+" from "+tupleset)
	n.Object, n.Relation = object, rel.Name
	w.step(Step{Phase: Enter, Node: n.ID})
	defer func() { w.step(Step{Phase: Exit, Node: n.ID, Outcome: n.Outcome}) }()

	recs, more, err := w.readAll(ctx, object, tupleset)
	found, undecided := false, false
	var ahead []readKey
	for i, r := range recs {
		if i >= w.opt.MaxFanout {
			break
		}
		ahead = append(ahead, w.plannedReads(r.key.GetUser(), target)...)
	}
	w.prefetch(ctx, ahead)
	if err != nil {
		undecided = true
		n.Notes = append(n.Notes, "read failed: "+err.Error())
	}
	evaluated := 0
	examined := map[string]bool{}
	for _, r := range recs {
		if found && !w.opt.AllPaths {
			break
		}
		u := r.key.GetUser()
		typ, _, _ := schema.SplitObject(u)
		if _, ok := w.model.Relation(typ, target); !ok {
			continue
		}
		if evaluated >= w.opt.MaxFanout {
			more = true
			break
		}
		evaluated++
		examined[u] = true
		if w.walkEdge(ctx, n, r, r.key.GetRelation(), r.key.GetUser(), target, false, depth) {
			found = true
		}
	}
	settled := found && !w.opt.AllPaths // a grant ends a short-circuiting walk
	if (more || evaluated < len(recs)) && !settled {
		n.Truncated = &Truncation{Examined: evaluated, Found: len(recs), Read: len(recs), More: more, What: tupleset, Object: object, Relation: tupleset}
		var targets []probeTarget
		if tr, ok := w.model.Relation(rel.Type, tupleset); ok {
			for _, ref := range tr.DirectTypes {
				if _, has := w.model.Relation(ref.GetType(), target); has {
					targets = append(targets, probeTarget{typ: ref.GetType(), relation: target})
				}
			}
		}
		var stillUndecided bool
		found, stillUndecided = w.probeRest(ctx, n, object, tupleset, targets, examined, found, func(r record) bool {
			return w.walkEdge(ctx, n, r, r.key.GetRelation(), r.key.GetUser(), target, true, depth)
		})
		undecided = undecided || stillUndecided
	}
	undecided = undecided || anyUndecided(n.Children)
	switch {
	case found:
		n.Outcome, n.Reason = Allowed, fmt.Sprintf("granted through %s", tupleset)
	case undecided:
		n.Outcome, n.Reason = Unknown, "not every "+tupleset+" edge could be examined"
	case len(recs) == 0 && err == nil:
		n.Outcome, n.Reason = Denied, fmt.Sprintf("no %s tuples on %s", tupleset, object)
	default:
		n.Outcome, n.Reason = Denied, fmt.Sprintf("the user is not %s of any %s of %s", target, tupleset, object)
	}
	return n
}

// contextual is the request's contextual tuples as the API takes them (nil
// when there are none).
func (w *walker) contextual() *openfgav1.ContextualTupleKeys {
	if len(w.req.Contextual) == 0 {
		return nil
	}
	return &openfgav1.ContextualTupleKeys{TupleKeys: w.req.Contextual}
}

// checkKey is the tuple key for checking the request's user against
// object#relation.
func (w *walker) checkKey(object, relation string) *openfgav1.CheckRequestTupleKey {
	return &openfgav1.CheckRequestTupleKey{User: w.req.User, Relation: relation, Object: object}
}
