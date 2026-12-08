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
			for _, f := range []func() []string{s.cfg.LoopProblems, s.cfg.StoreProblems} {
				if f != nil {
					h.Problems = append(h.Problems, f()...)
				}
			}
			if len(h.Problems) > 0 {
				h.Status = wire.StatusDegraded
			}
			WriteJSON(w, http.StatusOK, h)
		})
	}, Auth: AuthPublic})
}
