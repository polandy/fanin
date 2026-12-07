package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/decide"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// shapeOverturn is the body of the overturn command.
const shapeOverturn = `{"text": "<the correction>"}`

// Details of the decision commands' Ack.
const (
	detailConfirmed  = "confirmed"
	detailOverturned = "overturned: correction sent to the running worker"
	detailFollowUp   = "overturned: follow-up task "
)

// Decider records a worker's routine decision (internal/decide); it checks the run token.
type Decider interface {
	Decide(ctx context.Context, run model.RunID, token string, in faninmcp.Decide) (faninmcp.DecideAnswer, error)
}

// DecisionReview is the owner's review of the recorded decisions (internal/owner).
type DecisionReview interface {
	Decisions(ctx context.Context, openOnly bool) ([]model.Decision, error)
	// RecentDecisions returns the newest limit decisions and every open one, with the count of all.
	RecentDecisions(ctx context.Context, limit int) ([]model.Decision, int, error)
	ConfirmDecision(ctx context.Context, id string) error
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
			ds, err := s.cfg.Decisions.Decisions(r.Context(), r.URL.Query().Get("open") == "true")
			if err != nil {
				writeOwnerError(s, w, r, err)
				return
			}
			out := wire.Decisions{Decisions: []wire.Decision{}}
			for _, d := range ds {
				out.Decisions = append(out.Decisions, decisionDTO(d))
			}
			WriteJSON(w, http.StatusOK, out)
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
	review("POST /api/v1/decisions/{id}/confirm", func(s *Server, r *http.Request) (wire.Ack, error) {
		return wire.Ack{Detail: detailConfirmed}, s.cfg.Decisions.ConfirmDecision(r.Context(), r.PathValue("id"))
	})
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

func decisionDTO(d model.Decision) wire.Decision {
	opts := make([]wire.Option, 0, len(d.Options))
	for _, o := range d.Options {
		opts = append(opts, wire.Option{Label: o.Label, Description: o.Description, FreeText: o.FreeText})
	}
	return wire.Decision{ID: d.ID, TaskID: string(d.TaskID), RunID: string(d.RunID), Project: d.Project,
		Question: d.Question, Options: opts, Chosen: d.Chosen + 1, Why: d.Why, Important: d.Important, DecidedBy: d.DecidedBy, State: string(d.State),
		Text: d.Text, FollowUp: string(d.FollowUp), DecidedAt: d.DecidedAt, ResolvedAt: d.ResolvedAt}
}
