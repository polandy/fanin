package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

func init() { RegisterBuiltin(registerConfirm) }

// Details of the confirm routes' Ack.
const (
	detailApproved = "approved and applied"
	detailDenied   = "denied, nothing applied"
)

// noConfirmToken is the 500 of go and cancel while no confirm token is configured (SCENARIOS OA-73).
const noConfirmToken = "go and cancel need a confirm token and fanind has none; set owner_confirm_token_env in fanin.yaml " +
	"to a variable that holds a token different from the owner token, export it, and restart fanind"

// confirmReady answers false and writes the 500 when the owner channel or the confirm token is missing; go and
// cancel then change nothing (SCENARIOS OA-73).
func (s *Server) confirmReady(w http.ResponseWriter) bool {
	if s.cfg.Owner == nil {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
			"fanind runs without the owner channel; build api.Config with Owner")
		return false
	}
	if !s.confirmSet {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, noConfirmToken)
		return false
	}
	return true
}

// confirmationDTO is the wire form of a confirmation.
func confirmationDTO(c model.Confirmation) wire.Confirmation {
	return wire.Confirmation{ID: c.ID, Action: string(c.Action), Task: string(c.Task), ExpiresAt: c.ExpiresAt,
		Reason: c.Reason, Replacement: string(c.Replacement), Cascade: c.Cascade}
}

const noOwnerChannel = "fanind runs without the owner channel; build api.Config with Owner"

func requestGoHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.confirmReady(w) {
			return
		}
		c, err := s.cfg.Owner.RequestGo(r.Context(), model.TaskID(r.PathValue("id")))
		if err != nil {
			writeOwnerError(s, w, r, err)
			return
		}
		WriteJSON(w, http.StatusAccepted, confirmationDTO(c))
	})
}

func requestCancelHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.confirmReady(w) {
			return
		}
		// The body with its reason and replacement may be left out (SCENARIOS OA-8, OA-22).
		var req wire.CancelRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeOwnerError(s, w, r, &bodyError{shape: shapeCancel, err: err})
			return
		}
		c, err := s.cfg.Owner.RequestCancel(r.Context(), model.TaskID(r.PathValue("id")),
			model.TaskID(req.Replacement), req.Reason, req.Cascade)
		if err != nil {
			writeOwnerError(s, w, r, err)
			return
		}
		WriteJSON(w, http.StatusAccepted, confirmationDTO(c))
	})
}

func listConfirmationsHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Owner == nil {
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal, noOwnerChannel)
			return
		}
		cs, err := s.cfg.Owner.Confirmations(r.Context(), model.ConfirmPending)
		if err != nil {
			writeOwnerError(s, w, r, err)
			return
		}
		out := wire.Confirmations{Confirmations: make([]wire.Confirmation, 0, len(cs))}
		for _, c := range cs {
			out.Confirmations = append(out.Confirmations, confirmationDTO(c))
		}
		WriteJSON(w, http.StatusOK, out)
	})
}

func decideHandler(detail string, run func(Owner, *http.Request, string) error) func(*Server) http.Handler {
	return func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Owner == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal, noOwnerChannel)
				return
			}
			if err := run(s.cfg.Owner, r, r.PathValue("id")); err != nil {
				writeOwnerError(s, w, r, err)
				return
			}
			WriteJSON(w, http.StatusOK, wire.Ack{Status: wire.StatusOK, Detail: detail})
		})
	}
}

func registerConfirm(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/tasks/{id}/go", StartsWork: true, Handler: requestGoHandler})
	r.Add(Route{Pattern: "POST /api/v1/tasks/{id}/cancel", Handler: requestCancelHandler})
	r.Add(Route{Pattern: "GET /api/v1/confirmations", Handler: listConfirmationsHandler})
	r.Add(Route{Pattern: "POST " + ConfirmSessionPath, Handler: confirmSessionHandler})
	r.Add(Route{Pattern: "POST /api/v1/confirmations/{id}/approve", Auth: AuthConfirm, StartsWork: true,
		Handler: decideHandler(detailApproved, func(o Owner, r *http.Request, id string) error { return o.Approve(r.Context(), id) })})
	r.Add(Route{Pattern: "POST /api/v1/confirmations/{id}/deny", Auth: AuthConfirm,
		Handler: decideHandler(detailDenied, func(o Owner, r *http.Request, id string) error { return o.Deny(r.Context(), id) })})
}
