package trace

import (
	"fmt"
	"time"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/sykesm/openfga-explorer/internal/cond"
	"google.golang.org/protobuf/types/known/structpb"
)

// Outcome is the result of evaluating a node or link.
type Outcome string

const (
	Allowed Outcome = "allowed"
	Denied  Outcome = "denied"
	// Unknown means the walker could not decide within its budget.
	Unknown Outcome = "unknown"
	Errored Outcome = "error"
	// Skipped branches were not evaluated because the result was already decided.
	Skipped Outcome = "skipped"
)

// Kind identifies the role of a node in the trace graph.
type Kind string

const (
	KindRelation     Kind = "relation"     // object#relation
	KindUnion        Kind = "union"        // nested "or"
	KindIntersection Kind = "intersection" // nested "and"
	KindExclusion    Kind = "exclusion"    // nested "but not"
	KindDirect       Kind = "direct"       // type restrictions (tuples)
	KindTTU          Kind = "ttu"          // "X from Y"
	KindSubject      Kind = "subject"      // the user being checked (or a wildcard)
	KindBlocked      Kind = "blocked"      // a tuple whose condition failed
	KindCycle        Kind = "cycle"
	KindSkipped      Kind = "skipped"
	KindMore         Kind = "more" // truncated edges
)

// Symbol is an operator kind's set symbol ("∪", "∩", "∖"); empty for others.
func (k Kind) Symbol() string {
	switch k {
	case KindUnion:
		return "∪"
	case KindIntersection:
		return "∩"
	case KindExclusion:
		return "∖"
	}
	return ""
}

// Word is an operator kind as the model writes it ("or", "and", "but not").
func (k Kind) Word() string {
	switch k {
	case KindUnion:
		return "or"
	case KindIntersection:
		return "and"
	case KindExclusion:
		return "but not"
	}
	return ""
}

// Node is a step in the evaluation.
type Node struct {
	ID       int
	Kind     Kind
	Object   string
	Relation string
	Label    string
	// Expr is the rewrite expression evaluated at this node.
	Expr string
	// Op is set on relation nodes whose rewrite is a union, intersection, or exclusion.
	Op       Kind
	Outcome  Outcome
	Reason   string
	Notes    []string
	Children []*Link
	Server   *ServerVerdict
	// Truncated is set when not every edge was examined.
	Truncated *Truncation
	// Incomplete explains why edges here may have been missed: some edges were
	// never examined and no probe proved they cannot grant access.
	Incomplete string
	// Hint is what the server's Check said about a skipped branch (Allowed or
	// Denied), when guided evaluation asked; empty when not known.
	Hint Outcome
	// Checked lists the server Checks behind Hint (one per object for
	// "X from Y" branches), so a skipped branch can be traced on demand.
	Checked []BranchCheck
}

// BranchCheck is a server Check made to guide the walk.
type BranchCheck struct {
	Object, Relation string
	Known, Allowed   bool
}

// Link connects a node to one of its children.
type Link struct {
	Label string
	// Tuple is the tuple traversed by this link, if any.
	Tuple *Tuple
	Cond  *cond.Result
	// Role is "base" or "subtract" for exclusions.
	Role    string
	Outcome Outcome
	// Blocking marks the link that decided a denial (failed intersection branch,
	// matched exclusion, failed condition).
	Blocking bool
	// Probe is set when the edge was found through a targeted ListObjects probe.
	Probe bool
	Node  *Node
}

// Tuple is a tuple traversed during the walk.
type Tuple struct {
	User, Relation, Object string
	Condition              string
	Contextual             bool
}

// Key is the tuple's identity, object#relation (its condition is part of
// the tuple, not of its key).
func (t *Tuple) Key() string { return t.Object + "#" + t.Relation + "@" + t.User }

func (t *Tuple) String() string {
	s := t.Key()
	if t.Condition != "" {
		s += " [" + t.Condition + "]"
	}
	return s
}

// Truncation records unexamined edges.
type Truncation struct {
	// Examined is the number of edges evaluated.
	Examined int
	// Found is the number of relevant edges among the tuples read.
	Found int
	// Read is the number of tuples read; More is set when further pages exist.
	Read     int
	More     bool
	What     string // "userset" or the tupleset relation
	Object   string
	Relation string
}

// Summary describes the truncation, e.g. "examined 10 of 100+ userset edges".
func (t *Truncation) Summary() string {
	what := t.What + " edges"
	if t.What == "userset" {
		what = "userset (group-style) edges"
	}
	switch {
	case !t.More:
		return fmt.Sprintf("examined %d of %d %s", t.Examined, t.Found, what)
	case t.Found == 0:
		return fmt.Sprintf("no %s among the first %d tuples read; the rest were not read", what, t.Read)
	case t.Found < t.Read:
		return fmt.Sprintf("examined %d of the %d %s among the first %d tuples read; the rest were not read", t.Examined, t.Found, what, t.Read)
	}
	return fmt.Sprintf("examined %d of the first %d %s read; more were not read", t.Examined, t.Found, what)
}

// ServerVerdict is the result of a verification Check call.
type ServerVerdict struct {
	Allowed  bool
	Err      string
	Mismatch bool
}

// Phase of a step in the animation timeline.
type Phase string

const (
	Enter    Phase = "enter"
	Exit     Phase = "exit"
	Revisit  Phase = "revisit"
	Traverse Phase = "link"
)

// Step is an entry in the evaluation timeline, used for animation.
type Step struct {
	Phase   Phase
	Node    int
	From    int // for links
	Outcome Outcome
}

// Request is a check to explain.
type Request struct {
	Store, Model           string
	User, Relation, Object string
	Context                *structpb.Struct
	Contextual             []*openfgav1.TupleKey
	Consistency            openfgav1.ConsistencyPreference
}

// VerifyMode selects which relation nodes are verified with a server Check.
type VerifyMode string

const (
	VerifyNone VerifyMode = "none"
	// VerifyRoot verifies the root plus every undecided node.
	VerifyRoot VerifyMode = "root"
	VerifyAll  VerifyMode = "all"
)

// Options bounds a walk.
type Options struct {
	MaxCalls int
	MaxDepth int
	// MaxFanout is the number of edges evaluated per direct/tuple-to-userset node.
	MaxFanout int
	// MaxEdges is the number of edges read per node (in pages of 100).
	MaxEdges int
	// ProbeLimit is the number of ListObjects candidates looked up per probe.
	ProbeLimit int
	Timeout    time.Duration
	// AllPaths evaluates every branch instead of stopping at the first decision.
	AllPaths    bool
	Verify      VerifyMode
	VerifyLimit int
	// Parallel bounds concurrent lookahead reads. 0 uses the default; 1
	// disables lookahead (strictly sequential reads).
	Parallel int
	// Progress, if set, is called as the walk enters each relation.
	Progress func(Progress)
	// Unguided disables guided evaluation. Normally, when not evaluating every
	// path, the walker asks the server (one BatchCheck per "or"/"and") which
	// branches hold, evaluates a deciding branch first, and skips the rest.
	Unguided bool
}

// Evaluation orders, see Options.Order.
const (
	OrderGuided = "guided" // shortest explanation: the server picks the deciding branch
	OrderModel  = "model"  // branches in the order the model lists them
	OrderAll    = "all"    // every branch
)

// Order names how branches are evaluated.
func (o Options) Order() string {
	switch {
	case o.AllPaths:
		return OrderAll
	case o.Unguided:
		return OrderModel
	}
	return OrderGuided
}

// SetOrder sets AllPaths and Unguided from an evaluation order name.
func (o *Options) SetOrder(order string) {
	o.AllPaths = order == OrderAll
	o.Unguided = order == OrderModel
}

// Progress reports a walk in flight.
type Progress struct {
	Calls   int
	Current string // object#relation being evaluated
}

// DefaultOptions are the defaults used by the UI.
func DefaultOptions() Options {
	return Options{
		MaxCalls:    250,
		MaxDepth:    25,
		MaxFanout:   25,
		MaxEdges:    100,
		ProbeLimit:  25,
		Timeout:     15 * time.Second,
		Verify:      VerifyAll,
		VerifyLimit: 150,
		Parallel:    16,
	}
}

// Limits are the bounds a deployment sets on every walk (config's trace
// section); zero keeps the default.
type Limits struct {
	MaxCalls, MaxFanout, ProbeLimit int
	Timeout                         time.Duration
}

// Options are the default walk options within these limits; every walk
// (check page, scenario capture, CLI) starts from them.
func (l Limits) Options() Options {
	opt := DefaultOptions()
	if l.MaxCalls > 0 {
		opt.MaxCalls = l.MaxCalls
	}
	if l.MaxFanout > 0 {
		opt.MaxFanout = l.MaxFanout
	}
	if l.ProbeLimit > 0 {
		opt.ProbeLimit = l.ProbeLimit
	}
	if l.Timeout > 0 {
		opt.Timeout = l.Timeout
	}
	return opt
}

// Trace is the explained result of a check.
type Trace struct {
	Request     Request
	Options     Options
	Root        *Node
	Steps       []Step
	Calls       int
	VerifyCalls int
	Duration    time.Duration
	// Exhausted is set when the call budget or deadline stopped the walk.
	Exhausted  bool
	Mismatches int
	Nodes      int
	// GuidedSkips counts branches skipped because the server's Check had
	// already shown which branch decides (guided evaluation).
	GuidedSkips int
	// GroupsRuledOut counts userset edges (e.g. groups with access) not
	// walked because the server's Check says the user does not hold them.
	GroupsRuledOut int
	// The walk's calls by kind (ReadCalls + CheckCalls + ListCalls = Calls),
	// and TuplesRead, the tuples its Read calls returned. Tuples the server
	// reads inside its own Check and ListObjects calls are not known.
	ReadCalls, CheckCalls, ListCalls int
	TuplesRead                       int
	// CachedReads of the ReadCalls, and TuplesCached of the TuplesRead, were
	// answered by a read cache in front of the API rather than by OpenFGA.
	CachedReads, TuplesCached int
	// LookaheadUnused counts reads made ahead of the walk (to save time) that
	// it turned out not to need. They reached the server (or its cache) but
	// are not among the walk's calls.
	LookaheadUnused int
}

// Decision is the overall answer: the server verdict when available, else the walker's.
func (t *Trace) Decision() Outcome {
	if v := t.Root.Server; v != nil && v.Err == "" {
		if v.Allowed {
			return Allowed
		}
		return Denied
	}
	return t.Root.Outcome
}

// Gaps lists the reasons the walk may have missed granting paths: the call
// budget or deadline ran out, edge lists were cut short without a probe
// proving the rest irrelevant, or branches stayed undecided. An empty result
// means every branch the walk visited was examined completely.
func (t *Trace) Gaps() []string {
	var out []string
	if t.Exhausted {
		out = append(out, fmt.Sprintf("the call budget (%d calls) or time limit ran out", t.Options.MaxCalls))
	}
	seen := map[int]bool{}
	undecided := 0
	var walk func(n *Node)
	walk = func(n *Node) {
		if seen[n.ID] {
			return
		}
		seen[n.ID] = true
		if n.Incomplete != "" {
			where := n.Object + "#" + n.Relation
			out = append(out, where+": "+n.Incomplete)
		}
		if (n.Kind == KindRelation) && (n.Outcome == Unknown || n.Outcome == Errored) {
			undecided++
		}
		for _, l := range n.Children {
			if l.Node != nil {
				walk(l.Node)
			}
		}
	}
	walk(t.Root)
	if undecided > 0 {
		out = append(out, fmt.Sprintf("%d relation(s) stayed undecided (amber)", undecided))
	}
	return out
}
