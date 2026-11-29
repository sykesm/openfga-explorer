package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/sykesm/openfga-explorer/internal/fga"
	"github.com/sykesm/openfga-explorer/internal/schema"
	"github.com/sykesm/openfga-explorer/internal/trace"
	"google.golang.org/protobuf/types/known/structpb"
)

// "What can this user access?": ListObjects over the store's real tuples for
// a subject (an instance, or one of its usersets), one call per relation.
// Admin-only and bounded (see livequery.go).

type accessPanel struct {
	Object   string
	Subjects []string // the instance and its usersets that can be users
	Subject  string
	Types    []accessType
	Type     string
	Rels     []string // selected relations
	Context  string
	Ran      bool
	Results  []accessResult
	Err      string
	Calls    int
	Elapsed  time.Duration
	Allowed  bool
}

// accessType is an object type and the relations the subject could hold on it.
type accessType struct {
	Name string
	Rels []string
}

type accessResult struct {
	Relation  string
	Objects   []string
	Truncated bool // the server returned its maximum; there may be more
	Err       string
}

// accessSubjects lists the subjects an instance can be checked as.
func accessSubjects(m *schema.Model, obj string) []string {
	typ, _, _ := schema.SplitObject(obj)
	var out []string
	for _, ut := range m.UserTypes() {
		t, rel, _ := strings.Cut(ut, "#")
		if t != typ {
			continue
		}
		if rel == "" {
			out = append(out, obj)
		} else {
			out = append(out, obj+"#"+rel)
		}
	}
	return out
}

// plan fills in what the form offers and keeps what was asked that still
// applies: the subjects the object can be checked as (the first, when the
// one asked for is not among them), the types with relations that subject
// can reach, the type asked for (else the first), and the relations asked
// for that the type has. It fails when the object can be no relation's user.
func (p *accessPanel) plan(m *schema.Model) error {
	p.Subjects = accessSubjects(m, p.Object)
	if len(p.Subjects) == 0 {
		return fmt.Errorf("%s can't be the user of any relation in this model", p.Object)
	}
	if !slices.Contains(p.Subjects, p.Subject) {
		p.Subject = p.Subjects[0]
	}
	subj, err := schema.ParseSubject(p.Subject)
	if err != nil {
		return err
	}
	ut := subj.Type
	if subj.Relation != "" {
		ut += "#" + subj.Relation
	}
	p.Types = nil
	for _, tn := range m.TypeNames {
		reach := m.Reachable(tn, ut)
		var rels []string
		for _, rn := range m.Types[tn].RelationNames {
			if reach[rn] {
				rels = append(rels, rn)
			}
		}
		if len(rels) > 0 {
			p.Types = append(p.Types, accessType{Name: tn, Rels: rels})
		}
	}
	chosen := p.chosen()
	if chosen == nil && len(p.Types) > 0 {
		chosen = &p.Types[0]
		p.Type = chosen.Name
	}
	var rels []string
	for _, rel := range p.Rels {
		if chosen != nil && slices.Contains(chosen.Rels, rel) {
			rels = append(rels, rel)
		}
	}
	p.Rels = rels
	return nil
}

// chosen is the type the panel is set to, if the subject can reach it.
func (p *accessPanel) chosen() *accessType {
	for i := range p.Types {
		if p.Types[i].Name == p.Type {
			return &p.Types[i]
		}
	}
	return nil
}

func (s *Server) handleAccess(w http.ResponseWriter, r *http.Request, v *view) {
	q := r.URL.Query()
	p := &accessPanel{Object: q.Get("object"), Subject: q.Get("subject"), Type: q.Get("type"), Rels: q["rel"], Context: q.Get("context"),
		Allowed: s.liveAllowed(r)}
	v.Data = p
	defer s.render(w, "access", v)
	if !p.Allowed {
		p.Err = errNotAllowed.Error()
		return
	}
	if err := p.plan(v.Model); err != nil {
		p.Err = err.Error()
		return
	}
	// A run starts only from the form (an htmx request, which a link cannot
	// make): a link that carries run=1, from a ticket or another site, opens
	// the form filled in, and the person starts the live query themselves.
	if q.Get("run") == "" || p.chosen() == nil || r.Header.Get("HX-Request") == "" {
		return
	}
	if len(p.Rels) == 0 {
		p.Err = "choose at least one relation"
		return
	}
	var reqCtx *structpb.Struct
	if p.Context != "" {
		var err error
		if reqCtx, err = trace.ParseContext(p.Context); err != nil {
			p.Err = "request context: " + err.Error()
			return
		}
	}
	id := identity(r)
	done, err := s.live.start(id.Name, s.cfg.LiveQueries.RunsPerHour, time.Now())
	if err != nil {
		p.Err = err.Error()
		return
	}
	defer done()
	s.runAccess(r.Context(), v, p, reqCtx)
	s.log.Info("live query", "kind", "access", "identity", id.Name, "store", v.StoreID, "subject", p.Subject, "type", p.Type,
		"relations", len(p.Rels), "calls", p.Calls, "duration", p.Elapsed)
}

// runAccess lists the objects of the panel's type the subject has each
// chosen relation on, one ListObjects call per relation, within the live
// query budget and time limit. A relation that fails says why; the run stops
// at the time limit or when the budget runs out.
func (s *Server) runAccess(ctx context.Context, v *view, p *accessPanel, reqCtx *structpb.Struct) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.LiveQueries.Timeout)
	defer cancel()
	b := &budget{max: int64(s.cfg.LiveQueries.MaxChecks)}
	start := time.Now()
	p.Ran = true
	for _, rel := range p.Rels {
		res := accessResult{Relation: rel}
		if err := b.spend(1); err != nil {
			res.Err = err.Error()
			p.Results = append(p.Results, res)
			break
		}
		resp, err := s.fga.ListObjects(ctx, &openfgav1.ListObjectsRequest{StoreId: v.StoreID, AuthorizationModelId: v.ModelID,
			User: p.Subject, Relation: rel, Type: p.Type, Context: reqCtx})
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			res.Err = fmt.Sprintf("stopped: the run's %v time limit was reached", s.cfg.LiveQueries.Timeout)
		case err != nil:
			res.Err = err.Error()
		default:
			res.Objects = resp.GetObjects()
			slices.Sort(res.Objects)
			res.Truncated = len(res.Objects) >= fga.ListMax
		}
		p.Results = append(p.Results, res)
		if ctx.Err() != nil {
			break
		}
	}
	p.Calls, p.Elapsed = int(b.used.Load()), time.Since(start)
}
