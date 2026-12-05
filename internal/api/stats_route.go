package api

import (
	"context"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
)

// StatsRebuilder rebuilds the metrics facts from the event log and the ledger; the detail says what it wrote.
type StatsRebuilder interface {
	RebuildStats(ctx context.Context) (string, error)
}

func init() { RegisterBuiltin(registerStats) }

// registerStats serves POST /api/v1/stats/rebuild (SCENARIOS SF-7).
func registerStats(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/stats/rebuild", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Stats == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the stats service; build api.Config with Stats")
				return
			}
			detail, err := s.cfg.Stats.RebuildStats(r.Context())
			if err != nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "rebuild the stats facts: "+err.Error())
				return
			}
			WriteJSON(w, http.StatusOK, wire.Ack{Status: wire.StatusOK, Detail: detail})
		})
	}})
}
