package api

import (
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/drain"
)

// DrainNotice is what fanin drain, the drain's Ack and the web UI say while fanind drains (SCENARIOS DP-7).
const DrainNotice = "Draining: no new runs. Gates and merges continue."

// HoldNotice is what they say while the drain still waits for the verify runs in flight (SCENARIOS RP-53).
const HoldNotice = "Holding new verify runs; other work goes on."

// The Ack details of POST /api/v1/drain/cancel.
const (
	// DetailDrainCanceled is the detail of a cancel that ended a drain.
	DetailDrainCanceled = "drain canceled; new work starts again"
	// DetailNotDraining is the detail of a cancel when fanind does not drain.
	DetailNotDraining = "not draining; nothing to cancel"
)

func init() { RegisterBuiltin(registerDrain) }

// registerDrain adds POST /api/v1/drain, which drains fanind without stopping it (SCENARIOS RP-20, DP-7), and POST /api/v1/drain/cancel, which ends that
// drain (SCENARIOS DP-13).
func registerDrain(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/drain", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Drain == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without a drain switch; build api.Config with Drain")
				return
			}
			s.cfg.Drain.Start()
			notice := DrainNotice
			if stage, _ := s.cfg.Drain.Status(); stage == drain.StageVerifyHold {
				notice = HoldNotice
			}
			WriteJSON(w, http.StatusOK, wire.Ack{Status: wire.StatusOK, Detail: notice})
		})
	}})
	r.Add(Route{Pattern: "POST /api/v1/drain/cancel", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Drain == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without a drain switch; build api.Config with Drain")
				return
			}
			was, err := s.cfg.Drain.Cancel()
			if errors.Is(err, drain.ErrStopping) {
				WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
				return
			}
			detail := DetailNotDraining
			if was {
				detail = DetailDrainCanceled
			}
			WriteJSON(w, http.StatusOK, wire.Ack{Status: wire.StatusOK, Detail: detail})
		})
	}})
}

// drainSection is the drain in the snapshot, read at one moment (SCENARIOS DP-6, RP-53).
func drainSection(d *drain.State) wire.Drain {
	stage, verifying := d.Status()
	return wire.Drain{Draining: stage != drain.StageNone, Stage: string(stage), Verifying: verifying}
}

// writeDraining answers 503 to a command that would start work while fanind drains (SCENARIOS RP-20).
func writeDraining(w http.ResponseWriter) {
	WriteError(w, http.StatusServiceUnavailable, wire.CodeDraining, drain.ErrDraining.Error())
}

// refuseInDrain answers 503 instead of next in the full drain (SCENARIOS RP-20, RP-53).
func (s *Server) refuseInDrain(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Drain.On() {
			writeDraining(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}
