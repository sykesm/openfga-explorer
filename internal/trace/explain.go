package trace

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/sykesm/openfga-explorer/internal/cond"
)

// Explanation is a plain-language account of a decision: one sentence
// saying why, plus the steps behind it.
type Explanation struct {
	// Lead is why in one sentence, without restating the question or the
	// decision (whoever shows it shows those already): what was needed and
	// held, the objects access came through, or the reason it was denied.
	// It is empty for an allowed decision with nothing to say beyond yes
	// (e.g. a direct tuple, which the steps show).
	Lead string
	// Steps run from the user up to the object for allowed decisions, each
	// saying what it establishes for the user; for denied decisions they are
	// the reasons, from what the object requires down to what is missing.
	Steps []WhyStep
}

// WhyStep is one step of an explanation: a sentence, and the stored tuples and
// model rules it rests on.
type WhyStep struct {
	// ID identifies the step within its explanation, so steps refer to each
	// other by ID rather than by their wording.
	ID   int
	Text string
	// Reason marks a step that says why something does not hold.
	Reason   bool
	Evidence []Evidence
	// Nodes are the graph elements (Graph node IDs, see NodeID) the step
	// covers, from the node it establishes down to the one it rests on.
	Nodes []string
	// from holds the IDs of the steps this one builds on (see cite).
	from []int
	// base is Text before cite added "(from step N)".
	base string
	// down is the sentence for the top-down reading ("X, because Y"); empty
	// when Text reads both ways.
	down string
}

func (s WhyStep) String() string { return s.Text }

// EvidenceKind says what a step rests on.
type EvidenceKind string

const (
	// EvidenceTuple is a relationship tuple (stored, or contextual).
	EvidenceTuple EvidenceKind = "tuple"
	// EvidenceRule is part of the model: the definition of a relation.
	EvidenceRule EvidenceKind = "rule"
)

// Evidence is a tuple or a model rule a step rests on.
type Evidence struct {
	Kind EvidenceKind
	// Tuple is the tuple, IDs as stored (EvidenceTuple).
	Tuple Tuple
	// Ref is the relation the tuple is written under, or the rule's relation.
	Ref Ref
}

// Ref names a relation of the model as it applies to one object: the
// relation is defined on the object's type.
type Ref struct {
	Object, Relation string
	// Via is the part of the relation's definition the step uses, as the
	// model writes it: a type restriction for a tuple ("group#member",
	// "user with cond"), a branch for a rule ("viewer from parent"). Empty
	// when the step rests on the whole definition.
	Via string
}

// Type is the object's type ("document" for "document:readme").
func (r Ref) Type() string {
	t, _, _ := strings.Cut(r.Object, ":")
	return t
}

// String is "type#relation", or empty for the zero Ref.
func (r Ref) String() string {
	if r.Relation == "" {
		return ""
	}
	return r.Type() + "#" + r.Relation
}

// on is the Ref for the relation a node evaluates, through one part of it.
func on(n *Node, via string) Ref { return Ref{n.Object, n.Relation, via} }

// userRef is how a type restriction names a tuple's user: "user" for
// "user:anne", "user:*" for everyone, "group#member" for "group:eng#member".
func userRef(user string) string {
	typ, rest, _ := strings.Cut(user, ":")
	if rest == "*" {
		return typ + ":*"
	}
	if _, after, ok := strings.CutLast(rest, "#"); ok {
		return typ + "#" + after
	}
	return typ
}

// tupleEv is a link's tuple as evidence, through the type restriction its
// user matches.
func tupleEv(l *Link) Evidence {
	via := userRef(l.Tuple.User)
	if l.Cond != nil {
		via += " with " + l.Cond.Name
	}
	return Evidence{Kind: EvidenceTuple, Tuple: *l.Tuple, Ref: Ref{l.Tuple.Object, l.Tuple.Relation, via}}
}

func ruleEv(ref Ref) Evidence { return Evidence{Kind: EvidenceRule, Ref: ref} }

// add gives a new step its ID.
func (x *explainer) add(s WhyStep) WhyStep {
	x.ids++
	s.ID = x.ids
	return s
}

func (x *explainer) step(text string, ev ...Evidence) WhyStep {
	return x.add(WhyStep{Text: text, Evidence: ev})
}

// at sets the graph nodes a step covers.
func (s WhyStep) at(nodes []string) WhyStep { s.Nodes = nodes; return s }

// withDown sets the sentence for the top-down reading.
func (s WhyStep) withDown(text string) WhyStep { s.down = text; return s }

func (x *explainer) reason(ref Ref, format string, a ...any) WhyStep {
	s := WhyStep{Text: fmt.Sprintf(format, a...), Reason: true}
	if ref.Relation != "" {
		s.Evidence = []Evidence{ruleEv(ref)}
	}
	return x.add(s)
}

// Summary counts the steps and the tuples they rest on, e.g. "4 steps,
// from 3 tuples".
func (e Explanation) Summary() string {
	tuples := map[Tuple]bool{}
	for _, s := range e.Steps {
		for _, ev := range s.Evidence {
			if ev.Kind == EvidenceTuple {
				tuples[ev.Tuple] = true
			}
		}
	}
	out := plural(len(e.Steps), "step")
	if len(tuples) > 0 {
		out += ", from " + plural(len(tuples), "tuple")
	}
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// Explanation describes the trace in words. name renders object IDs for people
// (e.g. decoding percent-encoded IDs); nil uses them as is.
func (t *Trace) Explanation(name func(string) string) Explanation {
	if name == nil {
		name = func(s string) string { return s }
	}
	x := explainer{name: name, user: t.Request.User}
	switch t.Root.Outcome {
	case Allowed:
		steps := cite(dedupe(x.grant(t.Root, map[int]bool{}, false)))
		e := Explanation{Steps: steps}
		hops := x.hops()
		// The objects on the way (the one asked about is the question).
		if len(hops) > 0 && hops[len(hops)-1] == name(t.Request.Object) {
			hops = hops[:len(hops)-1]
		}
		switch {
		case len(x.needs) > 0:
			// An "and" is involved: name what was required rather than one chain.
			e.Lead = x.needLead(name(t.Request.User))
		case len(hops) > 0:
			e.Lead = fmt.Sprintf("Granted through %s.", strings.Join(hops, " → "))
		case len(steps) > 0:
			e.Lead = fmt.Sprintf("Because %s.", steps[0])
		}
		return e
	case Denied:
		why := x.why(t.Root, 0, map[int]bool{})
		steps := cite(dedupe(x.details))
		// Say when part of the denial rests on the server's word, not the walk.
		if t.GroupsRuledOut > 0 {
			steps = append(steps, x.reason(Ref{}, "%d group(s) were not walked: the server's Check says %s is not in them (per the server's Check; those groups were not walked — trace one to see why)", t.GroupsRuledOut, name(t.Request.User)))
		}
		return Explanation{Lead: sentence(why), Steps: steps}
	default:
		return Explanation{Lead: "The walk could not settle this within its limits; the text trace shows what it evaluated."}
	}
}

// needLead is the lead for a decision an intersection settled: what it
// needs, that the user has it, and the exclusions that did not apply, e.g.
// "can_view needs both viewer and “member from org”. user:anne has both,
// and “but not blocked from org” does not apply."
func (x *explainer) needLead(user string) string {
	each, them := "both", "both"
	if len(x.needs) > 2 {
		each, them = "all of", "all of them"
	}
	s := fmt.Sprintf("%s needs %s %s. %s has %s", x.needRel, each, joinAnd(x.needs), user, them)
	if len(x.cleared) > 0 {
		verb := "does"
		if len(x.cleared) > 1 {
			verb = "do"
		}
		s += fmt.Sprintf(", and %s %s not apply", joinAnd(x.cleared), verb)
	}
	return s + "."
}

// joinAnd lists words as prose: "a", "a and b", "a, b and c".
func joinAnd(w []string) string {
	if len(w) < 3 {
		return strings.Join(w, " and ")
	}
	return strings.Join(w[:len(w)-1], ", ") + " and " + w[len(w)-1]
}

// sentence makes a reason clause a sentence: a leading English word is
// capitalized (a relation or object name never is), and it ends with a
// period.
func sentence(clause string) string {
	first, rest, _ := strings.Cut(clause, " ")
	switch first {
	case "they", "none", "there", "no", "every", "the", "it":
		clause = strings.ToUpper(first[:1]) + first[1:] + " " + rest
	}
	return strings.TrimSuffix(clause, ".") + "."
}

type explainer struct {
	name func(string) string
	user string
	// needRel and needs are the relation and branches (quoted) of the first
	// intersection on the granting path, for the lead sentence.
	needRel string
	needs   []string
	cleared []string // exclusions checked on the granting path that did not apply
	path    []string // objects along the granting path, user side first
	details []WhyStep
	// last is the ID of the last step that established each node, so a
	// later step resting on a node already explained can still cite it.
	last map[int]int
	// ids is the last step ID given out.
	ids int
	// stack holds the nodes being explained, outermost first (see cover).
	stack []*Node
}

// cover is the graph nodes a step about node c covers: from the nearest
// relation at or above the node being explained (the one whose relation the
// step claims) down through the stack to c, outermost first.
func (x *explainer) cover(c *Node) []string {
	start := 0
	for i, n := range slices.Backward(x.stack) {
		if n.Kind == KindRelation {
			start = i
			break
		}
	}
	var out []string
	for _, n := range x.stack[start:] {
		out = append(out, NodeID(n.ID))
	}
	if c != nil && (len(x.stack) == 0 || x.stack[len(x.stack)-1] != c) {
		out = append(out, NodeID(c.ID))
	}
	return out
}

// hops lists the intermediate objects of the granting path, user side first.
func (x *explainer) hops() []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range x.path {
		if !seen[p] {
			seen[p] = true
			out = append(out, x.name(p))
		}
	}
	return out
}

func (x *explainer) via(obj string) {
	x.path = append(x.path, obj)
}

// grant returns the steps that make an allowed node allowed, ordered from
// the user upward. part is set inside an intersection or exclusion, where a
// branch establishes only part of its relation, so its step must not claim
// the whole relation.
func (x *explainer) grant(n *Node, seen map[int]bool, part bool) []WhyStep {
	if n == nil || seen[n.ID] {
		return nil
	}
	seen[n.ID] = true
	x.stack = append(x.stack, n)
	out := x.grantNode(n, seen, part)
	x.stack = x.stack[:len(x.stack)-1]
	if len(out) > 0 {
		if x.last == nil {
			x.last = map[int]int{}
		}
		x.last[n.ID] = out[len(out)-1].ID
	}
	return out
}

// grantNode is grant for a node not yet explained.
func (x *explainer) grantNode(n *Node, seen map[int]bool, part bool) []WhyStep {
	op := n.Op
	if n.Kind == KindUnion || n.Kind == KindIntersection || n.Kind == KindExclusion {
		op = n.Kind
	}
	who := x.name(x.user)
	var out []WhyStep
	var from []int // intersection: the last step of each branch
	switch op {
	case KindIntersection:
		for _, l := range n.Children {
			if l.Outcome == Allowed {
				branch := x.grantLink(n, l, seen, true)
				if len(branch) > 0 {
					from = append(from, branch[len(branch)-1].ID)
				} else if id, ok := x.last[l.Node.ID]; ok {
					from = append(from, id)
				}
				out = append(out, branch...)
			}
		}
		var parts []string
		for _, l := range n.Children {
			parts = append(parts, quoted(x.describeBranch(l)))
		}
		all := strings.Join(parts, " and ")
		each := "both "
		if len(parts) > 2 {
			each = "all of "
		}
		if part {
			out = append(out, x.add(WhyStep{Text: fmt.Sprintf("so %s has %s on %s", who, all, x.name(n.Object)), Evidence: []Evidence{ruleEv(on(n, ""))}, from: from, Nodes: x.cover(nil),
				down: fmt.Sprintf("%s has %s%s on %s", who, each, all, x.name(n.Object))}))
		} else {
			out = append(out, x.add(WhyStep{Text: fmt.Sprintf("so %s has %s on %s, which requires %s", who, n.Relation, x.name(n.Object), all), Evidence: []Evidence{ruleEv(on(n, ""))}, from: from, Nodes: x.cover(nil),
				down: fmt.Sprintf("%s has %s on %s, because they have %s%s", who, n.Relation, x.name(n.Object), each, all)}))
		}
		if x.needs == nil {
			x.needRel, x.needs = n.Relation, parts
		}
	case KindExclusion:
		for _, l := range n.Children {
			switch {
			case l.Role == "base" && l.Outcome == Allowed:
				out = append(out, x.grantLink(n, l, seen, true)...)
			case l.Role == "subtract":
				what := strings.TrimPrefix(x.describeBranch(l), "but not ")
				ev := ruleEv(on(n, "but not "+what))
				if part {
					out = append(out, x.step(fmt.Sprintf("%s does not have %s, so “but not %s” does not apply", who, quoted(what), what), ev).at(x.cover(l.Node)))
				} else {
					out = x.after(nil, out, x.step(fmt.Sprintf("so %s has %s on %s: they do not have %s, so “but not %s” does not apply", who, n.Relation, x.name(n.Object), quoted(what), what), ev).at(x.cover(l.Node)).
						withDown(fmt.Sprintf("%s has %s on %s, because they have what it needs and do not have %s", who, n.Relation, x.name(n.Object), quoted(what))))
				}
				x.cleared = append(x.cleared, "“but not "+what+"”")
			}
		}
	default:
		for _, l := range n.Children {
			if l.Outcome == Allowed && l.Role != "subtract" {
				out = append(out, x.grantLink(n, l, seen, part)...)
				break
			}
		}
	}
	return out
}

func (x *explainer) grantLink(parent *Node, l *Link, seen map[int]bool, part bool) []WhyStep {
	c := l.Node
	who := x.name(x.user)
	cond := ""
	if l.Cond != nil {
		cond = fmt.Sprintf(" (condition %s is met)", l.Cond.Name)
	}
	switch {
	case c.Kind == KindSubject && l.Tuple != nil:
		rel := l.Tuple.Relation
		if part {
			rel = "a direct " + rel + " tuple"
		}
		if strings.HasSuffix(c.Label, ":*") {
			return []WhyStep{x.step(fmt.Sprintf("%s has %s on %s, as everyone (%s) does%s", who, rel, x.name(l.Tuple.Object), c.Label, cond), tupleEv(l)).at(x.cover(c))}
		}
		x.via(l.Tuple.Object)
		return []WhyStep{x.step(fmt.Sprintf("%s has %s on %s%s", x.name(l.Tuple.User), rel, x.name(l.Tuple.Object), cond), tupleEv(l)).at(x.cover(c))}
	case l.Tuple != nil && c.Kind == KindRelation && strings.Contains(l.Tuple.User, "#"):
		// Userset edge: members of the group hold the relation.
		steps := x.grant(c, seen, false)
		x.via(l.Tuple.Object)
		rel := l.Tuple.Relation
		if part {
			rel = "a direct " + rel + " tuple"
		}
		return x.after(c, steps, x.step(fmt.Sprintf("so %s has %s on %s, granted to %s%s", who, rel, x.name(l.Tuple.Object), x.name(l.Tuple.User), cond), tupleEv(l)).at(x.cover(c)).
			withDown(fmt.Sprintf("%s has %s on %s, because %s has it%s", who, rel, x.name(l.Tuple.Object), x.name(l.Tuple.User), cond)))
	case l.Tuple != nil && c.Kind == KindRelation:
		// Tuple-to-userset edge: the object inherits through its parent (or org, …).
		steps := x.grant(c, seen, false)
		x.via(l.Tuple.Object)
		branch := c.Relation + " from " + l.Tuple.Relation
		rel := parent.Relation
		if part {
			rel = quoted(branch)
		}
		return x.after(c, steps, x.step(fmt.Sprintf("so %s has %s on %s, through %s on its %s %s%s", who, rel, x.name(l.Tuple.Object), c.Relation, l.Tuple.Relation, x.name(l.Tuple.User), cond),
			tupleEv(l), ruleEv(on(parent, branch))).at(x.cover(c)).
			withDown(fmt.Sprintf("%s has %s on %s, because they have %s on its %s %s%s", who, rel, x.name(l.Tuple.Object), c.Relation, l.Tuple.Relation, x.name(l.Tuple.User), cond)))
	case c.Kind == KindRelation && c.Object == parent.Object && l.Label == "computed":
		steps := x.grant(c, seen, false)
		if part {
			// The intersection or exclusion step names this branch.
			return steps
		}
		return x.after(c, steps, x.step(fmt.Sprintf("so %s has %s on %s, as anyone with %s does", who, parent.Relation, x.name(parent.Object), c.Relation), ruleEv(on(parent, c.Relation))).at(x.cover(c)).
			withDown(fmt.Sprintf("%s has %s on %s, because anyone with %s has it", who, parent.Relation, x.name(parent.Object), c.Relation)))
	default:
		return x.grant(c, seen, part)
	}
}

// describeBranch names a rewrite branch, e.g. "editor" or "member from org".
func (x *explainer) describeBranch(l *Link) string {
	n := l.Node
	switch n.Kind {
	case KindRelation:
		return n.Relation
	case KindDirect:
		return "a direct tuple"
	case KindTTU, KindSkipped:
		return n.Label
	case KindUnion, KindIntersection, KindExclusion:
		return "(" + n.Expr + ")"
	}
	return n.Label
}

// why explains a denied node in one clause and records supporting details.
// Each kind of node has its own explanation; a union (or a relation with one
// branch) lists why each branch failed.
func (x *explainer) why(n *Node, depth int, seen map[int]bool) string {
	if seen[n.ID] {
		return "no " + n.Relation
	}
	seen[n.ID] = true
	op := n.Op
	if n.Kind == KindUnion || n.Kind == KindIntersection || n.Kind == KindExclusion {
		op = n.Kind
	}
	switch op {
	case KindExclusion:
		if s, ok := x.whyExclusion(n, depth, seen); ok {
			return s
		}
	case KindIntersection:
		return x.whyIntersection(n, depth, seen)
	}
	switch n.Kind {
	case KindDirect:
		return whyDirect(n)
	case KindTTU:
		return x.whyTTU(n)
	case KindCycle:
		return "a cycle"
	case KindBlocked:
		return n.Reason
	}
	return x.whyUnion(n, depth, seen)
}

// whyExclusion explains a denied "but not": the exclusion applied (how the
// user got the excluded relation, which people act on), or the base did not
// hold. It returns false when neither explains it.
func (x *explainer) whyExclusion(n *Node, depth int, seen map[int]bool) (string, bool) {
	for _, l := range n.Children {
		if l.Role == "subtract" && l.Blocking {
			sub := &explainer{name: x.name, user: x.user}
			steps := sub.grant(l.Node, map[int]bool{}, true)
			x.details = append(x.details, steps...)
			what := strings.TrimPrefix(x.describeBranch(l), "but not ")
			if len(steps) > 0 {
				// The user-side fact is the one people act on (e.g. "is blocked on the org").
				return fmt.Sprintf("they are excluded by “but not %s” because %s", what, steps[0]), true
			}
			return fmt.Sprintf("they are excluded by “but not %s”", what), true
		}
	}
	for _, l := range n.Children {
		if l.Role == "base" && l.Outcome == Denied {
			return x.why(l.Node, depth+1, seen), true
		}
	}
	return "", false
}

// whyIntersection says which of the branches an "and" needs did not hold,
// recording why each failed (to a depth of 3).
func (x *explainer) whyIntersection(n *Node, depth int, seen map[int]bool) string {
	var req, missing []string
	for _, l := range n.Children {
		req = append(req, quoted(x.describeBranch(l)))
		if l.Outcome == Denied {
			missing = append(missing, quoted(x.describeBranch(l)))
			if depth < 3 {
				x.details = append(x.details, x.reason(on(n, x.describeBranch(l)), "%s: %s", x.describeBranch(l), x.why(l.Node, depth+1, seen)).at([]string{NodeID(n.ID), NodeID(l.Node.ID)}))
			}
		}
	}
	each, verb := "both", "does"
	if len(req) > 2 {
		each = "all of"
	}
	if len(missing) > 1 {
		verb = "do"
	}
	return fmt.Sprintf("%s needs %s %s, and %s %s not hold", n.Relation, each, joinAnd(req), joinAnd(missing), verb)
}

// whyDirect explains denied direct tuples: a tuple whose condition did not
// hold, groups the server ruled out without walking them, or no tuple.
func whyDirect(n *Node) string {
	for _, l := range n.Children {
		if l.Cond != nil && l.Outcome != Allowed && l.Tuple != nil {
			return fmt.Sprintf("the %s tuple's condition %s is %s", l.Tuple.Relation, l.Cond.Name, condWord(l.Cond.Status))
		}
	}
	ruled := 0
	for _, l := range n.Children {
		if l.Outcome == Skipped && l.Node != nil && l.Node.Hint == Denied {
			ruled++
		}
	}
	if ruled > 0 {
		return fmt.Sprintf("there is no direct tuple, and they are not in any of the %d group(s) that grant it (per the server's Check; those groups were not walked)", ruled)
	}
	return "there is no direct tuple"
}

// whyTTU explains a denied "from": no parent, or not the relation on the
// parents there are.
func (x *explainer) whyTTU(n *Node) string {
	if strings.HasPrefix(n.Reason, "no ") {
		return n.Reason
	}
	var parents []string
	for _, l := range n.Children {
		if l.Tuple != nil {
			parents = append(parents, x.name(l.Tuple.User))
		}
	}
	if len(parents) > 0 {
		return fmt.Sprintf("not %s (on %s)", n.Label, strings.Join(parents, ", "))
	}
	return "not " + n.Label
}

// whyUnion explains a union (or a single-branch relation) where every
// evaluated branch failed: one clause per branch, at most six.
func (x *explainer) whyUnion(n *Node, depth int, seen map[int]bool) string {
	var parts []string
	for _, l := range n.Children {
		if l.Outcome == Skipped {
			continue
		}
		c := l.Node
		switch c.Kind {
		case KindRelation:
			if c.Object == n.Object {
				parts = append(parts, "no "+c.Relation)
			} else if l.Tuple != nil && strings.Contains(l.Tuple.User, "#") {
				parts = append(parts, fmt.Sprintf("not in %s", x.name(l.Tuple.User)))
			} else {
				parts = append(parts, x.why(c, depth+1, seen))
			}
		case KindBlocked:
			parts = append(parts, c.Reason)
		default:
			parts = append(parts, x.why(c, depth+1, seen))
		}
		if len(parts) >= 6 {
			parts = append(parts, "…")
			break
		}
	}
	if len(parts) == 0 {
		return "nothing grants " + n.Relation
	}
	if depth == 0 && len(parts) > 1 {
		return "none of the ways to get it applies: " + strings.Join(parts, "; ")
	}
	return strings.Join(parts, "; ")
}

func condWord(status cond.Status) string {
	switch status {
	case cond.NotMet:
		return "false"
	case cond.Missing:
		return "missing parameters"
	default:
		return "an error"
	}
}

// dedupe drops a step that repeats an earlier one: the same sentence on the
// same evidence (the same fact reached twice). The step kept covers the
// graph nodes of both, and steps that built on the dropped one build on the
// one kept instead.
func dedupe(in []WhyStep) []WhyStep {
	kept := map[string]int{} // fact → index in out of the step kept
	alias := map[int]int{}   // dropped ID → kept ID
	var out []WhyStep
	for _, s := range in {
		lines := []string{s.Text}
		for _, ev := range s.Evidence {
			lines = append(lines, evidenceLine(ev))
		}
		fact := strings.Join(lines, "\n")
		if i, ok := kept[fact]; ok {
			alias[s.ID] = out[i].ID
			for _, n := range s.Nodes {
				if !slices.Contains(out[i].Nodes, n) {
					out[i].Nodes = append(out[i].Nodes, n)
				}
			}
			continue
		}
		kept[fact] = len(out)
		out = append(out, s)
	}
	if len(alias) == 0 {
		return out
	}
	for i := range out {
		var from []int
		for _, f := range out[i].from {
			if a, ok := alias[f]; ok {
				f = a
			}
			if !slices.Contains(from, f) {
				from = append(from, f)
			}
		}
		out[i].from = from
	}
	return out
}

// Format writes the steps as text: each numbered step, then its evidence
// indented below, one line each ("tuple  object#relation@user  (type#relation
// via restriction)" or "rule   type#relation via branch"). Reason steps are
// marked "✗" instead of numbered.
func (e Explanation) Format() string {
	var b strings.Builder
	n := 0
	for _, s := range e.Steps {
		if s.Reason {
			fmt.Fprintf(&b, "  ✗ %s\n", s.Text)
		} else {
			n++
			fmt.Fprintf(&b, "  %d. %s\n", n, s.Text)
		}
		for _, ev := range s.Evidence {
			fmt.Fprintf(&b, "       %s\n", evidenceLine(ev))
		}
	}
	return b.String()
}

// quoted sets off a branch of more than one word ("member from org") so it
// reads as one term in a sentence.
func quoted(branch string) string {
	if strings.Contains(branch, " ") && !strings.HasPrefix(branch, "(") {
		return "“" + branch + "”"
	}
	return branch
}

// after appends a step that builds on the last of steps or, when node c
// was explained earlier (so steps is empty), on the step that explained it.
func (x *explainer) after(c *Node, steps []WhyStep, s WhyStep) []WhyStep {
	if len(steps) > 0 {
		s.from = []int{steps[len(steps)-1].ID}
	} else if c != nil {
		if id, ok := x.last[c.ID]; ok {
			s.from = []int{id}
		}
	}
	return append(steps, s)
}

// cite numbers the steps (from 1) and notes "(from step N)" on a step that
// builds on any step other than the one just before it, so a "so …" is never
// read as following from the wrong step.
func cite(steps []WhyStep) []WhyStep {
	num := map[int]int{} // ID → number
	for i := range steps {
		steps[i].base = steps[i].Text
		var refs []int
		other := false
		for _, f := range steps[i].from {
			if k, ok := num[f]; ok && !slices.Contains(refs, k) {
				refs = append(refs, k)
				other = other || k != i
			}
		}
		num[steps[i].ID] = i + 1
		if !other {
			continue
		}
		slices.Sort(refs)
		steps[i].Text += " (" + stepRefs("from", refs) + ")"
	}
	return steps
}

// DownStep is a step in the top-down reading of an explanation (from the
// object to the user): the step, and under it the steps it builds on.
type DownStep struct {
	WhyStep
	// Sentence is the step for this reading ("X, because Y"); the embedded
	// Text is the user-up reading's.
	Sentence string
	// Repeat marks a step already shown higher up; it is named, not expanded.
	Repeat bool
	Under  []DownStep
}

// Down is the top-down reading of the steps (the way the walk reasons): the
// conclusion first, each step's supporting steps under it. Reasons, which
// nothing builds on, are roots of their own. The other reading of Steps.
func (e Explanation) Down() []DownStep {
	byID := map[int]int{} // ID → index in Steps
	used := map[int]bool{}
	for i, s := range e.Steps {
		byID[s.ID] = i
	}
	for _, s := range e.Steps {
		for _, f := range s.from {
			if k, ok := byID[f]; ok {
				used[k] = true
			}
		}
	}
	shown := map[int]bool{}
	var build func(i int) DownStep
	build = func(i int) DownStep {
		s := e.Steps[i]
		text := s.down
		if text == "" {
			text = strings.TrimPrefix(s.base, "so ")
		}
		d := DownStep{WhyStep: s, Sentence: text}
		if shown[i] {
			d.Repeat = true
			return d
		}
		shown[i] = true
		for _, f := range s.from {
			if k, ok := byID[f]; ok {
				d.Under = append(d.Under, build(k))
			}
		}
		return d
	}
	var out []DownStep
	for i := range slices.Backward(e.Steps) {
		if !used[i] {
			out = append(out, build(i))
		}
	}
	return out
}

// FormatDown writes Down as indented text, like Format.
func (e Explanation) FormatDown() string {
	var b strings.Builder
	var write func(d DownStep, depth int)
	write = func(d DownStep, depth int) {
		pad := strings.Repeat("  ", depth)
		if d.Repeat {
			fmt.Fprintf(&b, "  %s- %s (see above)\n", pad, d.Sentence)
			return
		}
		mark := "-"
		if d.Reason {
			mark = "✗"
		}
		fmt.Fprintf(&b, "  %s%s %s\n", pad, mark, d.Sentence)
		for _, ev := range d.Evidence {
			fmt.Fprintf(&b, "  %s    %s\n", pad, evidenceLine(ev))
		}
		for _, u := range d.Under {
			write(u, depth+1)
		}
	}
	for _, d := range e.Down() {
		write(d, 0)
	}
	return b.String()
}

// DownFlat is the top-down reading as a numbered list instead of a tree: the
// steps in the same order as Down, each listed once, and a step whose
// supporting steps are not simply the next one says which they are
// ("(see steps 3 and 7)").
func (e Explanation) DownFlat() []DownStep {
	var out []DownStep
	num := map[int]int{} // step ID → number in out
	var add func(d DownStep)
	add = func(d DownStep) {
		if d.Repeat {
			return
		}
		out = append(out, d)
		num[d.ID] = len(out)
		for _, u := range d.Under {
			add(u)
		}
	}
	for _, d := range e.Down() {
		add(d)
	}
	for i := range out {
		var refs []int
		for _, u := range out[i].Under {
			if k, ok := num[u.ID]; ok {
				refs = append(refs, k)
			}
		}
		if len(refs) == 0 || (len(refs) == 1 && refs[0] == i+2) {
			continue
		}
		out[i].Sentence += " (" + stepRefs("see", refs) + ")"
	}
	return out
}

// evidenceLine is one piece of evidence as text: "tuple  object#relation@user
// with cond (contextual, not stored)  (type#relation via restriction)" or
// "rule   type#relation via branch".
func evidenceLine(ev Evidence) string {
	ref := ev.Ref.String()
	if ev.Ref.Via != "" {
		ref += " via " + ev.Ref.Via
	}
	if ev.Kind != EvidenceTuple {
		return "rule   " + ref
	}
	t := ev.Tuple.Key()
	if ev.Tuple.Condition != "" {
		t += " with " + ev.Tuple.Condition
	}
	if ev.Tuple.Contextual {
		t += " (contextual, not stored)"
	}
	return "tuple  " + t + "  (" + ref + ")"
}

// stepRefs names steps by number after a word: "from step 2", "see steps 1,
// 3 and 4".
func stepRefs(word string, refs []int) string {
	words := make([]string, len(refs))
	for i, k := range refs {
		words[i] = strconv.Itoa(k)
	}
	if len(words) == 1 {
		return word + " step " + words[0]
	}
	return word + " steps " + strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}
