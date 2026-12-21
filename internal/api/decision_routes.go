package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/decide"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// shapeOverturn is the body of the overturn command.
const shapeOverturn = `{"text": "<the correction>"}`

// msgConfirmGone is the answer of the removed confirm routes (fanin-1063).
const msgConfirmGone = "confirming a decision is gone: a decision is confirmed when its PR merges (fanin-1063); " +
	"to change one, overturn it: POST /api/v1/decisions/{id}/overturn"

// Paging of GET /api/v1/decisions.
const (
	// DefaultDecisionLimit is the page size without limit=.
	DefaultDecisionLimit = 50
	// MaxDecisionLimit is the largest page a request may ask for.
	MaxDecisionLimit = 200
)

// Details of the decision commands' Ack.
const (
	detailOverturned = "overturned: correction sent to the running worker"
	detailFollowUp   = "overturned: follow-up task "
)

// Decider records a worker's routine decision (internal/decide); it checks the run token.
type Decider interface {
	Decide(ctx context.Context, run model.RunID, token string, in faninmcp.Decide) (faninmcp.DecideAnswer, error)
}

// DecisionReview reads the decisions log and the task's decisions and overturns one (internal/owner).
type DecisionReview interface {
	Decisions(ctx context.Context, openOnly bool) ([]model.Decision, error)
	// DecisionsPage reads one page of the log, newest first.
	DecisionsPage(ctx context.Context, q store.DecisionQuery) (store.DecisionPage, error)
	// TaskDecisions lists every decision of a task, oldest first.
	TaskDecisions(ctx context.Context, task model.TaskID) ([]model.Decision, error)
	OverturnDecision(ctx context.Context, id, text string) (owner.Overturn, error)
}

func init() { RegisterBuiltin(registerDecisions) }

// registerDecisions serves the worker's fanin_decide route and the owner's review routes (SCENARIOS OA-40..OA-44).
func registerDecisions(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/runs/{id}/decide", Auth: AuthRun, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Decide == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the decide service; build api.Config with Decide")
				return
			}
			var in faninmcp.Decide
			if err := decodeStrict(r.Body, &in); err != nil {
				writeReportError(s, w, r, &reportBodyError{err: err})
				return
			}
			res, err := s.cfg.Decide.Decide(r.Context(), model.RunID(r.PathValue("id")), bearer(r), in)
			switch {
			case errors.Is(err, model.ErrInvalidDecision), errors.Is(err, decide.ErrNotRoutine):
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
			case errors.Is(err, decide.ErrHighImpact):
				WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
			case err != nil:
				writeReportError(s, w, r, err)
			default:
				WriteJSON(w, http.StatusOK, res)
			}
		})
	}})
	r.Add(Route{Pattern: "GET /api/v1/decisions", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Decisions == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the decision review; build api.Config with Decisions")
				return
			}
			out, status, err := decisionsLog(r, s.cfg.Decisions)
			switch {
			case status != 0:
				WriteError(w, status, wire.CodeBadRequest, err.Error())
			case err != nil:
				writeOwnerError(s, w, r, err)
			default:
				WriteJSON(w, http.StatusOK, out)
			}
		})
	}})
	review := func(pattern string, fn func(s *Server, r *http.Request) (wire.Ack, error)) {
		r.Add(Route{Pattern: pattern, Handler: func(s *Server) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s.cfg.Decisions == nil {
					WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
						"fanind runs without the decision review; build api.Config with Decisions")
					return
				}
				ack, err := fn(s, r)
				if err != nil {
					writeOwnerError(s, w, r, err)
					return
				}
				ack.Status = wire.StatusOK
				WriteJSON(w, http.StatusOK, ack)
			})
		}})
	}
	for _, pattern := range []string{"POST /api/v1/decisions/confirm", "POST /api/v1/decisions/{id}/confirm"} {
		r.Add(Route{Pattern: pattern, Handler: func(*Server) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				WriteError(w, http.StatusGone, wire.CodeGone, msgConfirmGone)
			})
		}})
	}
	review("POST /api/v1/decisions/{id}/overturn", overturnDecision)
}

// overturnDecision runs DecisionReview.OverturnDecision with the wire.OverturnRequest body.
func overturnDecision(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.OverturnRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeOverturn, err: err}
	}
	res, err := s.cfg.Decisions.OverturnDecision(r.Context(), r.PathValue("id"), req.Text)
	if err != nil {
		return wire.Ack{}, err
	}
	if res.FollowUp != "" {
		return wire.Ack{Detail: detailFollowUp + string(res.FollowUp)}, nil
	}
	return wire.Ack{Detail: detailOverturned}, nil
}

// decisionsLog answers GET /api/v1/decisions: the filters project, state and q, the cursor before and limit. A
// bad parameter is a non-zero status with its message; open=true keeps the old unpaged list of unsettled decisions.
func decisionsLog(r *http.Request, rev DecisionReview) (wire.Decisions, int, error) {
	q := r.URL.Query()
	if q.Get("open") == "true" {
		ds, err := rev.Decisions(r.Context(), true)
		out := wire.Decisions{Decisions: []wire.Decision{}, Total: len(ds)}
		for _, d := range ds {
			out.Decisions = append(out.Decisions, decisionDTO(d))
		}
		return out, 0, err
	}
	query := store.DecisionQuery{Project: q.Get("project"), Text: strings.TrimSpace(q.Get("q")), Before: q.Get("before"),
		Limit: DefaultDecisionLimit}
	if st := q.Get("state"); st != "" {
		if _, err := model.ParseDecisionState(st); err != nil {
			return wire.Decisions{}, http.StatusBadRequest, fmt.Errorf("state %q is not a decision state; use one of %s", st,
				allowedDecisionStates())
		}
		query.State = st
	}
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > MaxDecisionLimit {
			return wire.Decisions{}, http.StatusBadRequest, fmt.Errorf("limit %q is not a number from 1 to %d; send a page size in that range", l, MaxDecisionLimit)
		}
		query.Limit = n
	}
	page, err := rev.DecisionsPage(r.Context(), query)
	if errors.Is(err, store.ErrInvalid) {
		return wire.Decisions{}, http.StatusBadRequest, err
	}
	out := wire.Decisions{Decisions: make([]wire.Decision, 0, len(page.Decisions)), Total: page.Total, NextBefore: page.NextBefore}
	for _, d := range page.Decisions {
		out.Decisions = append(out.Decisions, decisionDTO(d))
	}
	return out, 0, err
}

// allowedDecisionStates lists the states GET /api/v1/decisions accepts, comma-separated.
func allowedDecisionStates() string {
	names := make([]string, 0, len(model.AllDecisionStates))
	for _, s := range model.AllDecisionStates {
		names = append(names, string(s))
	}
	return strings.Join(names, ", ")
}

func decisionDTO(d model.Decision) wire.Decision {
	opts := make([]wire.Option, 0, len(d.Options))
	for _, o := range d.Options {
		opts = append(opts, wire.Option{Label: o.Label, Description: o.Description, FreeText: o.FreeText})
	}
	return wire.Decision{ID: d.ID, TaskID: string(d.TaskID), RunID: string(d.RunID), Project: d.Project,
		Question: d.Question, Options: opts, Chosen: d.Chosen + 1, Why: d.Why, Important: d.Important, DecidedBy: d.DecidedBy, State: string(d.State),
		Text: d.Text, FollowUp: string(d.FollowUp), ResolvedBy: d.ResolvedBy, PR: d.PR, SpecPath: d.SpecPath, SpecAnchor: d.SpecAnchor, SpecMissing: d.SpecMissing, DecidedAt: d.DecidedAt,
		ResolvedAt: d.ResolvedAt}
}
