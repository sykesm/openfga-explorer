package trace

import (
	"context"
	"time"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/sykesm/openfga-explorer/internal/fga"
	"github.com/sykesm/openfga-explorer/internal/schema"
)

// record is a tuple returned from a read, with its origin.
type record struct {
	key        *openfgav1.TupleKey
	contextual bool
}

// readKey identifies one Read API page.
type readKey struct{ object, relation, user, token string }

// readEntry is a Read result, shared between the walk and lookahead reads.
type readEntry struct {
	done   chan struct{}
	tuples []*openfgav1.TupleKey
	next   string
	err    error
	cached bool // answered by the read cache in front of the API
	// charged is set (under walker.mu) once the walk uses the entry: only
	// then does it count as one of the walk's calls.
	charged bool
}

// fetch returns the Read result for k, issuing the call at most once per walk.
// A read lookahead already issued (or finished) is shared, not repeated. The
// walk is charged one call the first time it uses an entry, whoever issued
// it, so its calls, budget and decisions are the same with or without
// lookahead.
func (w *walker) fetch(ctx context.Context, k readKey) *readEntry {
	w.mu.Lock()
	e, ok := w.rcache[k]
	charge := !ok || !e.charged
	if charge {
		if err := w.budget(); err != nil {
			w.mu.Unlock() // budget failures are not cached: a later call may still be allowed
			e := &readEntry{done: make(chan struct{}), err: err}
			close(e.done)
			return e
		}
		w.calls.Add(1)
		w.readCalls.Add(1)
	}
	if !ok {
		e = &readEntry{done: make(chan struct{})}
		w.rcache[k] = e
	}
	e.charged = true
	w.mu.Unlock()
	if !ok {
		w.issue(ctx, k, e)
	}
	<-e.done
	if charge && e.err == nil {
		w.tuplesRead.Add(int64(len(e.tuples)))
		if e.cached {
			w.cachedReads.Add(1)
			w.tuplesCached.Add(int64(len(e.tuples)))
		}
	}
	return e
}

// issue makes the Read call for k and completes e.
func (w *walker) issue(ctx context.Context, k readKey, e *readEntry) {
	defer close(e.done)
	rctx, cached := fga.WithCacheReport(ctx)
	resp, err := fga.ReadPage(rctx, w.api, w.req.Store, &openfgav1.ReadRequestTupleKey{Object: k.object, Relation: k.relation, User: k.user}, 100, k.token, w.req.Consistency)
	if err != nil {
		e.err = err
		return
	}
	for _, t := range resp.GetTuples() {
		e.tuples = append(e.tuples, t.GetKey())
	}
	e.next, e.cached = resp.GetContinuationToken(), *cached
}

// read reads one page of tuples matching the filter, merging contextual tuples on the first page.
func (w *walker) read(ctx context.Context, object, relation, user, token string) ([]record, string, error) {
	e := w.fetch(ctx, readKey{object, relation, user, token})
	if e.err != nil {
		return nil, "", e.err
	}
	var out []record
	if token == "" {
		for _, ct := range w.req.Contextual {
			if ct.GetObject() == object && ct.GetRelation() == relation && (user == "" || ct.GetUser() == user) {
				out = append(out, record{key: ct, contextual: true})
			}
		}
	}
	for _, t := range e.tuples {
		out = append(out, record{key: t})
	}
	return out, e.next, nil
}

// prefetch issues reads concurrently ahead of the (sequential) walk. The walk
// later finds them in the cache and is charged for them only then (see
// fetch), so its decisions and step order are the same as without lookahead;
// only latency changes. Lookahead has its own allowance (up to MaxCalls
// reads, while the walk has budget left) and never marks the walk as out of
// budget. Reads the walk never uses are reported as LookaheadUnused.
func (w *walker) prefetch(ctx context.Context, keys []readKey) {
	if w.opt.Parallel <= 1 {
		return
	}
	for _, k := range keys {
		select {
		case w.sem <- struct{}{}:
		default:
			return // lookahead is saturated; the walk will read on demand
		}
		w.mu.Lock()
		_, seen := w.rcache[k]
		allowed := !seen && int(w.calls.Load()) < w.opt.MaxCalls && int(w.lookahead.Load()) < w.opt.MaxCalls && time.Now().Before(w.deadline)
		var e *readEntry
		if allowed {
			e = &readEntry{done: make(chan struct{})}
			w.rcache[k] = e
			w.lookahead.Add(1)
		}
		w.mu.Unlock()
		if !allowed {
			<-w.sem
			continue
		}
		go func() {
			defer func() { <-w.sem }()
			w.issue(ctx, k, e)
		}()
	}
}

// lookaheadUnused counts the lookahead reads the walk never used.
func (w *walker) lookaheadUnused() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, e := range w.rcache {
		if !e.charged {
			n++
		}
	}
	return n
}

// plannedReads lists the first-page reads evaluating object#relation will
// need on that object (following computed relations on the same object).
func (w *walker) plannedReads(object, relation string) []readKey {
	var out []readKey
	seen := map[string]bool{}
	var visit func(rel string)
	visit = func(rel string) {
		if seen[rel] {
			return
		}
		seen[rel] = true
		typ, _, _ := schema.SplitObject(object)
		r, ok := w.model.Relation(typ, rel)
		if !ok {
			return
		}
		// Both sides of a "but not" are evaluated, so both need their reads.
		for u := range schema.Leaves(r.Rewrite) {
			switch v := u.GetUserset().(type) {
			case *openfgav1.Userset_This:
				usersets := false
				for _, ref := range r.DirectTypes {
					switch {
					case refAcceptsSubject(ref, w.subj):
						out = append(out, readKey{object, rel, w.subj.String(), ""})
					case ref.GetWildcard() != nil && ref.GetType() == w.subj.Type && w.subj.Relation == "":
						out = append(out, readKey{object, rel, w.subj.Type + ":*", ""})
					case ref.GetRelation() != "":
						usersets = true
					}
				}
				if usersets {
					out = append(out, readKey{object, rel, "", ""})
				}
			case *openfgav1.Userset_ComputedUserset:
				visit(v.ComputedUserset.GetRelation())
			case *openfgav1.Userset_TupleToUserset:
				out = append(out, readKey{object, v.TupleToUserset.GetTupleset().GetRelation(), "", ""})
			}
		}
	}
	visit(relation)
	return out
}

// readAll reads up to MaxEdges tuples. more reports whether further pages exist.
func (w *walker) readAll(ctx context.Context, object, relation string) (recs []record, more bool, err error) {
	token := ""
	for {
		page, next, err := w.read(ctx, object, relation, "", token)
		recs = append(recs, page...)
		if err != nil {
			return recs, next != "", err
		}
		if next == "" {
			return recs, false, nil
		}
		if len(recs) >= w.opt.MaxEdges {
			return recs, true, nil
		}
		token = next
	}
}
