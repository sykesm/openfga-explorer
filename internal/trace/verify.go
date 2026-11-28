package trace

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/sykesm/openfga-explorer/internal/fga"
)

// serverChecks runs Check for object#relation keys (BatchCheck when the
// server supports it), remembering results for verification.
func (w *walker) serverChecks(ctx context.Context, keys []string) map[string]bool {
	out := map[string]bool{}
	var todo []string
	seen := map[string]bool{}
	w.mu.Lock()
	for _, k := range keys {
		if v, ok := w.known[k]; ok {
			out[k] = v
		} else if !seen[k] {
			seen[k] = true
			todo = append(todo, k)
		}
	}
	w.mu.Unlock()
	if len(todo) == 0 || w.budget() != nil {
		return out
	}
	ctuples := w.contextual()
	tk := func(k string) *openfgav1.CheckRequestTupleKey {
		i := strings.LastIndexByte(k, '#')
		return w.checkKey(k[:i], k[i+1:])
	}
	record := func(k string, v bool) {
		w.mu.Lock()
		w.known[k] = v
		w.mu.Unlock()
		out[k] = v
	}
	if bc, ok := w.api.(fga.BatchChecker); ok && len(todo) <= batchSize {
		w.calls.Add(1)
		w.checkCalls.Add(1)
		req := &openfgav1.BatchCheckRequest{StoreId: w.req.Store, AuthorizationModelId: w.req.Model, Consistency: w.req.Consistency}
		for i, k := range todo {
			req.Checks = append(req.Checks, &openfgav1.BatchCheckItem{TupleKey: tk(k), ContextualTuples: ctuples, Context: w.req.Context, CorrelationId: strconv.Itoa(i)})
		}
		if resp, err := bc.BatchCheck(ctx, req); err == nil {
			for i, k := range todo {
				if r := resp.GetResult()[strconv.Itoa(i)]; r != nil && r.GetError() == nil {
					record(k, r.GetAllowed())
				}
			}
			return out
		}
	}
	for _, k := range todo {
		if w.budget() != nil {
			break
		}
		w.calls.Add(1)
		w.checkCalls.Add(1)
		req := &openfgav1.CheckRequest{StoreId: w.req.Store, AuthorizationModelId: w.req.Model, TupleKey: tk(k), Context: w.req.Context, Consistency: w.req.Consistency, ContextualTuples: ctuples}
		if resp, err := w.api.Check(ctx, req); err == nil {
			record(k, resp.GetAllowed())
		}
	}
	return out
}

// verify runs server Checks for relation nodes and records mismatches.
func (w *walker) verify(ctx context.Context, root *Node) int {
	if w.opt.Verify == VerifyNone {
		return 0
	}
	var targets []*Node
	for _, n := range w.relNodes {
		switch {
		case n == root:
			targets = append(targets, n)
		case w.opt.Verify == VerifyAll, n.Outcome == Unknown || n.Outcome == Errored:
			targets = append(targets, n)
		}
		if len(targets) >= w.opt.VerifyLimit {
			break
		}
	}
	// Relations the guidance already checked need no second call.
	var remaining []*Node
	w.mu.Lock()
	for _, n := range targets {
		if v, ok := w.known[n.Object+"#"+n.Relation]; ok {
			w.setVerdict(n, v, nil)
		} else {
			remaining = append(remaining, n)
		}
	}
	w.mu.Unlock()
	targets = remaining
	if bc, ok := w.api.(fga.BatchChecker); ok && w.verifyBatch(ctx, bc, targets) {
		return len(targets)
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, n := range targets {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			req := &openfgav1.CheckRequest{
				StoreId: w.req.Store, AuthorizationModelId: w.req.Model,
				TupleKey: w.checkKey(n.Object, n.Relation), ContextualTuples: w.contextual(),
				Context: w.req.Context, Consistency: w.req.Consistency,
			}
			resp, err := w.api.Check(ctx, req)
			w.setVerdict(n, resp.GetAllowed(), err)
		})
	}
	wg.Wait()
	return len(targets)
}

// batchSize matches OpenFGA's default maximum checks per BatchCheck request.
const batchSize = 50

// verifyBatch verifies nodes with BatchCheck, a few requests instead of one
// per node. It reports false (so the caller falls back to individual Checks)
// when the server does not support BatchCheck.
func (w *walker) verifyBatch(ctx context.Context, bc fga.BatchChecker, targets []*Node) bool {
	ctuples := w.contextual()
	type chunk struct{ nodes []*Node }
	var chunks []chunk
	for i := 0; i < len(targets); i += batchSize {
		chunks = append(chunks, chunk{targets[i:min(i+batchSize, len(targets))]})
	}
	var wg sync.WaitGroup
	var unsupported atomic.Bool
	for _, c := range chunks {
		wg.Go(func() {
			req := &openfgav1.BatchCheckRequest{StoreId: w.req.Store, AuthorizationModelId: w.req.Model, Consistency: w.req.Consistency}
			for i, n := range c.nodes {
				req.Checks = append(req.Checks, &openfgav1.BatchCheckItem{
					TupleKey:         w.checkKey(n.Object, n.Relation),
					ContextualTuples: ctuples, Context: w.req.Context, CorrelationId: strconv.Itoa(i),
				})
			}
			resp, err := bc.BatchCheck(ctx, req)
			var fe *fga.Error
			if errors.As(err, &fe) && (fe.Status == 404 || fe.Status == 501 || fe.Code == "unimplemented") {
				unsupported.Store(true)
				return
			}
			for i, n := range c.nodes {
				if err != nil {
					w.setVerdict(n, false, err)
					continue
				}
				r := resp.GetResult()[strconv.Itoa(i)]
				var rerr error
				if e := r.GetError(); e != nil {
					rerr = errors.New(e.GetMessage())
				}
				w.setVerdict(n, r.GetAllowed(), rerr)
			}
		})
	}
	wg.Wait()
	return !unsupported.Load()
}

func (w *walker) setVerdict(n *Node, allowed bool, err error) {
	v := &ServerVerdict{}
	if err != nil {
		v.Err = err.Error()
	} else {
		v.Allowed = allowed
		v.Mismatch = (n.Outcome == Allowed && !allowed) || (n.Outcome == Denied && allowed)
	}
	n.Server = v
}
