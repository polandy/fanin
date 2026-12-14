package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/reserve"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Reserver hands out series numbers to the task of a run (internal/reserve); it checks the run token.
type Reserver interface {
	Reserve(ctx context.Context, run model.RunID, token string, in faninmcp.Reserve) (faninmcp.ReserveAnswer, error)
}

func init() { RegisterBuiltin(registerReserve) }

// registerReserve serves the worker's fanin_reserve route (SCENARIOS CH-52).
func registerReserve(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/runs/{id}/reserve", Auth: AuthRun, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Reserve == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the reserve service; build api.Config with Reserve")
				return
			}
			var in faninmcp.Reserve
			if err := decodeStrict(r.Body, &in); err != nil {
				writeReportError(s, w, r, &reportBodyError{err: err})
				return
			}
			res, err := s.cfg.Reserve.Reserve(r.Context(), model.RunID(r.PathValue("id")), bearer(r), in)
			switch {
			case errors.Is(err, reserve.ErrOff), errors.Is(err, reserve.ErrSeries):
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
			case errors.Is(err, reserve.ErrUnreadable):
				WriteError(w, http.StatusServiceUnavailable, wire.CodeBusy, err.Error())
			case err != nil:
				writeReportError(s, w, r, err)
			default:
				WriteJSON(w, http.StatusOK, res)
			}
		})
	}})
}
