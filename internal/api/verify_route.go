package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Verifier runs a run's verify tier (internal/verify); it checks the run token.
type Verifier interface {
	Run(ctx context.Context, run model.RunID, token string) (faninmcp.VerifyResult, error)
}

func init() { RegisterBuiltin(registerVerify) }

// registerVerify serves POST /api/v1/runs/{id}/verify, which blocks until the steps end (SCENARIOS AW-17).
func registerVerify(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/runs/{id}/verify", Auth: AuthRun, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Verify == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the verify service; build api.Config with Verify")
				return
			}
			var in faninmcp.Verify
			if err := decodeStrict(r.Body, &in); err != nil {
				writeReportError(s, w, r, &reportBodyError{err: err})
				return
			}
			end, err := s.cfg.Drain.BeginVerify(r.PathValue("id"))
			if err != nil {
				writeDraining(w)
				return
			}
			defer end()
			res, err := s.cfg.Verify.Run(r.Context(), model.RunID(r.PathValue("id")), bearer(r))
			switch {
			case errors.Is(err, verify.ErrNotConfigured), errors.Is(err, verify.ErrNoWorktree):
				WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
			case err != nil:
				writeReportError(s, w, r, err)
			default:
				WriteJSON(w, http.StatusOK, res)
			}
		})
	}})
}
