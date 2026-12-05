package api

import (
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
)

// detailDrain is the Ack detail of POST /api/v1/drain.
const detailDrain = "fanind drains: no new work starts; what is in flight runs to completion"

func init() { RegisterBuiltin(registerDrain) }

// registerDrain adds POST /api/v1/drain, which drains fanind without stopping it (SCENARIOS RP-16, DP-7).
func registerDrain(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/drain", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Drain == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without a drain switch; build api.Config with Drain")
				return
			}
			s.cfg.Drain.Start()
			WriteJSON(w, http.StatusOK, wire.Ack{Status: wire.StatusOK, Detail: detailDrain})
		})
	}})
}
