package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// The sign-in cookies. The session cookie holds the signed-in user for SessionTTL; the flow cookie holds one
// sign-in's state, nonce and PKCE verifier from /auth/login to /auth/callback.
const (
	SessionCookie = "fanin_session"
	flowCookie    = "fanin_oidc"
	// SessionTTL is how long a session lives after its last renewal.
	SessionTTL = 30 * 24 * time.Hour
	// sessionRenewAfter is how old a session gets before a request using it renews it.
	sessionRenewAfter = time.Hour
	flowTTL           = 10 * time.Minute
	flowPath          = "/auth/"

	sealSession = "session"
	sealFlow    = "flow"
)

// sessionKeyLabel derives the cookie signing key from the owner token, so rotating the token ends every session.
const sessionKeyLabel = "fanin web session key v1"

// session is the payload of the session cookie.
type session struct {
	User    string `json:"u"`
	Issued  int64  `json:"i"`
	Expires int64  `json:"e"`
}

// flow is the payload of the flow cookie.
type flow struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Return   string `json:"r"`
	Expires  int64  `json:"e"`
}

func sessionKey(ownerToken string) []byte {
	mac := hmac.New(sha256.New, []byte(ownerToken))
	mac.Write([]byte(sessionKeyLabel))
	return mac.Sum(nil)
}

func (s *Server) mac(kind, payload string) string {
	return macWith(s.sessionKey, kind, payload)
}

func macWith(key []byte, kind, payload string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(kind + "." + payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// seal encodes v as a signed cookie value; kind keeps a flow cookie from passing as a session.
func (s *Server) seal(kind string, v any) string {
	return sealWith(s.sessionKey, kind, v)
}

// sealWith is seal with its own signing key.
func sealWith(key []byte, kind string, v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic("api: encode cookie payload: " + err.Error())
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + macWith(key, kind, payload)
}

// unseal checks the signature of value and decodes its payload into v.
func (s *Server) unseal(kind, value string, v any) bool {
	return unsealWith(s.sessionKey, kind, value, v)
}

// unsealWith is unseal with its own signing key.
func unsealWith(key []byte, kind, value string, v any) bool {
	payload, sig, found := strings.Cut(value, ".")
	if !found || !hmac.Equal([]byte(sig), []byte(macWith(key, kind, payload))) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	return err == nil && json.Unmarshal(raw, v) == nil
}

// secureCookies is true when the UI is served over https, which fanind learns from the public redirect URL.
func (s *Server) secureCookies() bool {
	return s.oidc != nil && strings.HasPrefix(s.oidc.redirect, "https://")
}

func (s *Server) setCookie(w http.ResponseWriter, name, value, path string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: path, MaxAge: int(ttl / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.secureCookies()})
}

// startSession signs user in: it sets a fresh session cookie.
func (s *Server) startSession(w http.ResponseWriter, user string) {
	now := s.cfg.Clock.Now()
	val := s.seal(sealSession, session{User: user, Issued: now.Unix(), Expires: now.Add(SessionTTL).Unix()})
	s.setCookie(w, SessionCookie, val, "/", SessionTTL)
}

// endSession tells the browser to drop the session cookie.
func (s *Server) endSession(w http.ResponseWriter) {
	s.setCookie(w, SessionCookie, "", "/", -time.Second)
}

// sessionUser returns the user of r's valid session cookie, empty without one. A session older than
// sessionRenewAfter is renewed on the answer, so the 30 days run from its last use.
func (s *Server) sessionUser(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return ""
	}
	var ses session
	if !s.unseal(sealSession, c.Value, &ses) || ses.User == "" {
		return ""
	}
	now := s.cfg.Clock.Now()
	if !now.Before(time.Unix(ses.Expires, 0)) {
		return ""
	}
	if now.Sub(time.Unix(ses.Issued, 0)) >= sessionRenewAfter {
		s.startSession(w, ses.User)
	}
	return ses.User
}
