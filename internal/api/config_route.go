package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/reload"
)

// Reloader loads the config directory again and applies it; its answer is the detail of the reload.
type Reloader interface {
	Reload(ctx context.Context) (string, error)
}

func init() { RegisterBuiltin(registerConfig) }

// registerConfig adds POST /api/v1/config/reload (SCENARIOS CR-9): the owner's reload trigger. Without a
// reloader it answers 500 and reloads nothing.
func registerConfig(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/config/reload", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Reload == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the config reloader; build api.Config with Reload")
				return
			}
			detail, err := s.cfg.Reload.Reload(r.Context())
			switch {
			case errors.Is(err, reload.ErrConfig):
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
			case errors.Is(err, reload.ErrRefused):
				WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
			case err != nil:
				s.Logger().ErrorContext(r.Context(), "api: config reload", "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal, err.Error())
			default:
				WriteJSON(w, http.StatusOK, wire.Ack{Status: wire.StatusOK, Detail: detail})
			}
		})
	}})
}
