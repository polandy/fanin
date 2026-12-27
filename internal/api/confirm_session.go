package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// The confirm session: the web UI trades the confirm token once for this cookie, which approves and denies from the
// UI's own origin (SCENARIOS OA-79, ADR-0024).
const (
	// ConfirmSessionPath is where the web UI sends the confirm token the owner typed.
	ConfirmSessionPath = "/api/v1/confirmations/session"
	// ConfirmCookie holds the confirm session; only the confirmation routes see it.
	ConfirmCookie     = "fanin_confirm"
	confirmCookiePath = "/api/v1/confirmations"
	// ConfirmSessionTTL is how long one unlock lets the web UI approve and deny.
	ConfirmSessionTTL = 8 * time.Hour

	sealConfirm = "confirm"
	// confirmKeyLabel derives the confirm cookie's key from the confirm token, so the owner token cannot forge it.
	confirmKeyLabel = "fanin web confirm key v1"
)

// confirmSession is the payload of the confirm cookie.
type confirmSession struct {
	Issued  int64 `json:"i"`
	Expires int64 `json:"e"`
}

func confirmKey(confirmToken string) []byte {
	mac := hmac.New(sha256.New, []byte(confirmToken))
	mac.Write([]byte(confirmKeyLabel))
	return mac.Sum(nil)
}

// confirmTokenMatches reports whether token is the configured confirm token; an unset one matches nothing.
func (s *Server) confirmTokenMatches(token string) bool {
	sum := sha256.Sum256([]byte(token))
	return s.confirmSet && token != "" && subtle.ConstantTimeCompare(sum[:], s.confirmHash[:]) == 1
}

// confirmCookieValid reports whether r carries an unexpired confirm cookie signed with the confirm token's key.
func (s *Server) confirmCookieValid(r *http.Request) bool {
	_, ok := s.confirmExpiry(r)
	return ok
}

// confirmExpiry is when the confirm cookie of r expires; false without a valid, unexpired one.
func (s *Server) confirmExpiry(r *http.Request) (time.Time, bool) {
	c, err := r.Cookie(ConfirmCookie)
	if err != nil || !s.confirmSet {
		return time.Time{}, false
	}
	var cs confirmSession
	if !unsealWith(s.confirmKey, sealConfirm, c.Value, &cs) {
		return time.Time{}, false
	}
	until := time.Unix(cs.Expires, 0).UTC()
	return until, s.cfg.Clock.Now().Before(until)
}

func (s *Server) setConfirmCookie(w http.ResponseWriter, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: ConfirmCookie, Value: value, Path: confirmCookiePath, MaxAge: int(ttl / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: s.secureCookies()})
}

// endConfirmSession tells the browser to drop the confirm cookie.
func (s *Server) endConfirmSession(w http.ResponseWriter) {
	s.setConfirmCookie(w, "", -time.Second)
}

// confirmSessionReadHandler says whether this browser may approve; it sets no cookie (SCENARIOS UT-17).
func confirmSessionReadHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.confirmSet {
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal, noConfirmToken)
			return
		}
		var out wire.ConfirmSession
		if until, ok := s.confirmExpiry(r); ok {
			out = wire.ConfirmSession{Unlocked: true, Until: &until}
		}
		WriteJSON(w, http.StatusOK, out)
	})
}

// confirmSessionHandler checks the confirm token in the body and sets the confirm cookie; the token is never echoed.
func confirmSessionHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.confirmSet {
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal, noConfirmToken)
			return
		}
		var req wire.ConfirmSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
				`the body must be {"token": "<confirm token>"}: `+err.Error())
			return
		}
		if !s.confirmTokenMatches(strings.TrimSpace(req.Token)) {
			WriteError(w, http.StatusUnauthorized, wire.CodeUnauthorized,
				"that is not the confirm token; type the value of the variable owner_confirm_token_env names")
			return
		}
		now := s.cfg.Clock.Now()
		until := now.Add(ConfirmSessionTTL)
		s.setConfirmCookie(w, sealWith(s.confirmKey, sealConfirm, confirmSession{Issued: now.Unix(), Expires: until.Unix()}),
			ConfirmSessionTTL)
		WriteJSON(w, http.StatusOK, wire.Ack{Status: wire.StatusOK,
			Detail: "approvals unlocked in this browser until " + until.UTC().Format(time.RFC3339)})
	})
}

// confirmActor returns the confirm actor for a request that carries the confirm token, or no bearer and a valid
// confirm cookie from the UI's own origin. A bearer decides alone: the owner or queue token is refused with 401
// even beside the cookie, and an unset confirm token matches nothing.
func (s *Server) confirmActor(w http.ResponseWriter, r *http.Request) string {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix); ok {
		if s.confirmTokenMatches(token) {
			return model.ActorConfirm
		}
	} else if s.confirmCookieValid(r) {
		if crossOrigin(r) {
			WriteError(w, http.StatusForbidden, wire.CodeForbidden, "an approval by the confirm cookie must come from the "+
				"web UI's own origin; approve in the UI or with fanin confirm")
			return ""
		}
		return model.ActorConfirm
	}
	WriteError(w, http.StatusUnauthorized, wire.CodeUnauthorized,
		"approving or denying needs the confirm token; send it as 'Authorization: Bearer <token>' "+
			"(owner_confirm_token_env), or unlock approvals in the web UI; the owner token cannot approve")
	return ""
}
