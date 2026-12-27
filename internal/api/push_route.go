package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Pusher delivers a run's branch and opens or reuses its PR (internal/sched Pusher); it checks the run token.
type Pusher interface {
	Push(ctx context.Context, run model.RunID, token string, in faninmcp.Push) (faninmcp.PushAnswer, error)
}

func init() { RegisterBuiltin(registerPush) }

// registerPush serves the worker's fanin_push route (SCENARIOS RH-35 to RH-37).
func registerPush(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/runs/{id}/push", Auth: AuthRun, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Push == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the push service; build api.Config with Push")
				return
			}
			var in faninmcp.Push
			if err := decodeStrict(r.Body, &in); err != nil {
				writeReportError(s, w, r, &reportBodyError{err: err})
				return
			}
			// The push delivers after its verify tier, so all of it counts as one in the drain (RP-20).
			end, err := s.cfg.Drain.BeginVerify(r.PathValue("id"))
			if err != nil {
				s.writeRefused(w, r, store.RepeatPush, &in, err)
				return
			}
			defer end()
			res, err := s.cfg.Push.Push(r.Context(), model.RunID(r.PathValue("id")), bearer(r), in)
			switch {
			case errors.Is(err, drain.ErrDraining): // before ErrPushRefused, which wraps it
				end()
				s.writeRefused(w, r, store.RepeatPush, &in, err)
			case errors.Is(err, faninmcp.ErrPushRefused):
				s.taken(r, store.RepeatPush)
				WriteError(w, http.StatusForbidden, wire.CodeForbidden, err.Error())
			case errors.Is(err, faninmcp.ErrPushNotDelivered):
				s.taken(r, store.RepeatPush)
				WriteError(w, http.StatusBadGateway, wire.CodeDeliveryFailed, err.Error())
			case err != nil:
				writeReportError(s, w, r, err)
			default:
				s.taken(r, store.RepeatPush)
				WriteJSON(w, http.StatusOK, res)
			}
		})
	}})
}
