package api

import (
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
)

// detailReap is the Ack detail of POST /api/v1/reap.
const detailReap = "fanind runs a reaper pass now"

func init() { RegisterBuiltin(registerReap) }

// registerReap adds POST /api/v1/reap, which asks the scheduler for one reaper pass (SCENARIOS SW-16).
func registerReap(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/reap", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Reap == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without a reaper trigger; build api.Config with Reap")
				return
			}
			s.cfg.Reap.Request()
			WriteJSON(w, http.StatusOK, wire.Ack{Status: wire.StatusOK, Detail: detailReap})
		})
	}})
}
