package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Asker asks the owner a run's question and waits for the answer (internal/ask); it checks the run token.
type Asker interface {
	Ask(ctx context.Context, run model.RunID, token string, in faninmcp.Ask) (faninmcp.AskAnswer, error)
}

func init() { RegisterBuiltin(registerAsk) }

// registerAsk serves POST /api/v1/runs/{id}/ask, which blocks until the question is closed (SCENARIOS AW-21).
func registerAsk(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/runs/{id}/ask", Auth: AuthRun, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Ask == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the ask service; build api.Config with Ask")
				return
			}
			var in faninmcp.Ask
			if err := decodeStrict(r.Body, &in); err != nil {
				writeReportError(s, w, r, &reportBodyError{err: err})
				return
			}
			res, err := s.cfg.Ask.Ask(r.Context(), model.RunID(r.PathValue("id")), bearer(r), in)
			switch {
			case errors.Is(err, model.ErrInvalidQuestion):
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
			case err != nil:
				writeReportError(s, w, r, err)
			default:
				WriteJSON(w, http.StatusOK, res)
			}
		})
	}})
}
