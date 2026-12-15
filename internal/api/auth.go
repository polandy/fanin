package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

const bearerPrefix = "Bearer "

// credential is how a request proved who it is.
type credential int

const (
	credNone credential = iota
	credToken
	credSession
	credProxy
	// credWrongToken is a bearer token that is not the owner token; nothing else can rescue the request.
	credWrongToken
)

// identity is the outcome of reading a request's credentials.
type identity struct {
	// actor is the owner for the token, else the signed-in or proxy user.
	actor string
	via   credential
}

// identify reads r's credentials in order: the bearer token, the session cookie, the trusted proxy's user. A bearer
// token that is present decides alone. It may set a renewed session cookie on w.
func (s *Server) identify(w http.ResponseWriter, r *http.Request) identity {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix); ok {
		sum := sha256.Sum256([]byte(token))
		if subtle.ConstantTimeCompare(sum[:], s.tokenHash[:]) == 1 {
			return identity{actor: model.ActorOwner, via: credToken}
		}
		return identity{via: credWrongToken}
	}
	if user := s.sessionUser(w, r); user != "" {
		return identity{actor: user, via: credSession}
	}
	if user := s.proxyUser(r); user != "" {
		return identity{actor: user, via: credProxy}
	}
	return identity{}
}

// commandActor returns who a command acts for: the queue token on an AuthQueue route, else the owner.
func (s *Server) commandActor(w http.ResponseWriter, r *http.Request, auth Auth) string {
	if auth == AuthQueue && s.queueSet {
		if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix); ok && token != "" {
			sum := sha256.Sum256([]byte(token))
			if subtle.ConstantTimeCompare(sum[:], s.queueHash[:]) == 1 {
				return model.ActorQueue
			}
		}
	}
	return s.ownerActor(w, r, true)
}

// confirmActor returns the confirm actor for a request that carries the confirm token; the owner token, the queue
// token, a session and a proxy user are refused with 401, and an unset confirm token matches nothing.
func (s *Server) confirmActor(w http.ResponseWriter, r *http.Request) string {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix); ok && token != "" && s.confirmSet {
		sum := sha256.Sum256([]byte(token))
		if subtle.ConstantTimeCompare(sum[:], s.confirmHash[:]) == 1 {
			return model.ActorConfirm
		}
	}
	WriteError(w, http.StatusUnauthorized, wire.CodeUnauthorized,
		"approving or denying needs the confirm token; send it as 'Authorization: Bearer <token>' "+
			"(owner_confirm_token_env); the owner token cannot approve")
	return ""
}

// ownerActor returns who a request acts for. It writes the refusal and returns empty otherwise; a wrong token is
// never rescued by a session or the proxy, and a command by session or proxy must come from the UI's own origin.
func (s *Server) ownerActor(w http.ResponseWriter, r *http.Request, command bool) string {
	id := s.identify(w, r)
	switch id.via {
	case credWrongToken:
		WriteError(w, http.StatusUnauthorized, wire.CodeUnauthorized,
			"the owner token is wrong; send the configured one as 'Authorization: Bearer <token>'")
		return ""
	case credNone:
		WriteError(w, http.StatusUnauthorized, wire.CodeUnauthorized, s.needOwner(command))
		return ""
	case credSession, credProxy:
		if command && crossOrigin(r) {
			WriteError(w, http.StatusForbidden, wire.CodeForbidden, "a browser-authenticated command must come from the "+
				"web UI's own origin; send it from the UI or use the owner token")
			return ""
		}
	case credToken:
	}
	return id.actor
}

func (s *Server) needOwner(command bool) string {
	what := "this endpoint needs the owner"
	if command {
		what = "command endpoints need the owner"
	}
	if s.oidc != nil {
		return what + "; sign in at " + LoginPath + " or send the owner token as 'Authorization: Bearer <token>'"
	}
	return what + "; send the owner token as 'Authorization: Bearer <token>'"
}

// readGuard lets a GET through for the owner only, whatever the handler does; an unreadable credential is a 401.
func (s *Server) readGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor := s.ownerActor(w, r, false)
		if actor == "" {
			return
		}
		next.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), actor)))
	})
}

// webhookHeaderPrefixes mark forge webhook deliveries; a webhook authenticates with its own signature on its own route.
var webhookHeaderPrefixes = []string{"x-github-", "x-gitea-", "x-gogs-", "x-gitlab-", "x-hub-signature"}

// hasWebhookHeader reports whether h carries a forge webhook delivery header.
func hasWebhookHeader(h http.Header) bool {
	for name := range h {
		lower := strings.ToLower(name)
		for _, p := range webhookHeaderPrefixes {
			if strings.HasPrefix(lower, p) {
				return true
			}
		}
	}
	return false
}
