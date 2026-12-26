package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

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

// shapeGo is the body shape of go a bodyError names.
const shapeGo = `{"origin": "web|cli|mcp|api", "approves_now": <bool>} or no body`

// decodeOptional reads a body that may be left out into req; a body that is no JSON of shape is a bodyError.
func decodeOptional(r *http.Request, shape string, req any) error {
	if err := json.NewDecoder(r.Body).Decode(req); err != nil && !errors.Is(err, io.EOF) {
		return &bodyError{shape: shape, err: err}
	}
	return nil
}

// confirmAsk checks the origin of a go or cancel, empty meaning api; an unknown one writes the 400 and answers false.
func confirmAsk(w http.ResponseWriter, origin string, approvesNow bool) (model.ConfirmAsk, bool) {
	ask := model.ConfirmAsk{Origin: model.ConfirmOrigin(origin), ApprovesNow: approvesNow}
	if origin == "" {
		ask.Origin = model.ConfirmOriginAPI
	}
	if !ask.Origin.Valid() {
		names := make([]string, len(model.ConfirmOrigins))
		for i, o := range model.ConfirmOrigins {
			names[i] = string(o)
		}
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
			fmt.Sprintf("origin: %q is not one of %s", origin, strings.Join(names, ", ")))
		return model.ConfirmAsk{}, false
	}
	return ask, true
}

// writeAsked answers 202 with the confirmation and whether this request stored it.
func writeAsked(w http.ResponseWriter, c model.Confirmation) {
	dto := confirmationDTO(c)
	dto.Created = &c.Created
	WriteJSON(w, http.StatusAccepted, dto)
}

func requestGoHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.confirmReady(w) {
			return
		}
		var req wire.GoRequest
		if err := decodeOptional(r, shapeGo, &req); err != nil {
			writeOwnerError(s, w, r, err)
			return
		}
		ask, ok := confirmAsk(w, req.Origin, req.ApprovesNow)
		if !ok {
			return
		}
		c, err := s.cfg.Owner.RequestGo(r.Context(), model.TaskID(r.PathValue("id")), ask)
		if err != nil {
			writeOwnerError(s, w, r, err)
			return
		}
		writeAsked(w, c)
	})
}

func requestCancelHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.confirmReady(w) {
			return
		}
		// The body with its reason and replacement may be left out (SCENARIOS OA-8, OA-22).
		var req wire.CancelRequest
		if err := decodeOptional(r, shapeCancel, &req); err != nil {
			writeOwnerError(s, w, r, err)
			return
		}
		ask, ok := confirmAsk(w, req.Origin, req.ApprovesNow)
		if !ok {
			return
		}
		c, err := s.cfg.Owner.RequestCancel(r.Context(), model.TaskID(r.PathValue("id")),
			model.TaskID(req.Replacement), req.Reason, req.Cascade, ask)
		if err != nil {
			writeOwnerError(s, w, r, err)
			return
		}
		writeAsked(w, c)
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

// confirmedBy is how the guard let approval r in: a request without a bearer passed on the confirm cookie alone.
func confirmedBy(r *http.Request) model.ConfirmBy {
	if _, bearer := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix); bearer {
		return model.ConfirmByToken
	}
	return model.ConfirmBySession
}

func registerConfirm(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/tasks/{id}/go", StartsWork: true, Handler: requestGoHandler})
	r.Add(Route{Pattern: "POST /api/v1/tasks/{id}/cancel", Handler: requestCancelHandler})
	r.Add(Route{Pattern: "GET /api/v1/confirmations", Handler: listConfirmationsHandler})
	r.Add(Route{Pattern: "POST " + ConfirmSessionPath, Handler: confirmSessionHandler})
	r.Add(Route{Pattern: "POST /api/v1/confirmations/{id}/approve", Auth: AuthConfirm, StartsWork: true,
		Handler: decideHandler(detailApproved, func(o Owner, r *http.Request, id string) error {
			return o.Approve(r.Context(), id, confirmedBy(r))
		})})
	r.Add(Route{Pattern: "POST /api/v1/confirmations/{id}/deny", Auth: AuthConfirm,
		Handler: decideHandler(detailDenied, func(o Owner, r *http.Request, id string) error { return o.Deny(r.Context(), id) })})
}
