package api

import (
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/version"
)

func init() { RegisterBuiltin(registerHealth) }

func registerHealth(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/health", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			h := wire.Health{Status: wire.StatusOK, Version: version.Version, Commit: version.CommitID()}
			if f := s.cfg.ForgeTokens; f != nil {
				h.ForgeTokens = f()
			}
			WriteJSON(w, http.StatusOK, h)
		})
	}, Auth: AuthPublic})
}
