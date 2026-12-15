package api

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
)

const (
	// stateBytes and verifierBytes size the random values of one sign-in.
	stateBytes    = 16
	verifierBytes = 32
	// asciiControl bounds the control characters a return target may not hold.
	asciiControl = 0x20
	asciiDelete  = 0x7f
)

func init() { RegisterBuiltin(registerAuth) }

func registerAuth(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/whoami", Auth: AuthPublic, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.whoami)
	}})
	r.Add(Route{Pattern: "GET " + LoginPath, Auth: AuthPublic, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.login)
	}})
	r.Add(Route{Pattern: "GET " + CallbackPath, Auth: AuthPublic, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.callback)
	}})
	r.Add(Route{Pattern: "POST " + LogoutPath, Auth: AuthPublic, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.logout)
	}})
}

func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	id := s.identify(w, r)
	out := wire.WhoAmI{ProxyUser: s.proxyUser(r), OIDC: s.oidc != nil, Session: id.via == credSession}
	if id.via != credNone && id.via != credWrongToken {
		out.User = id.actor
	}
	WriteJSON(w, http.StatusOK, out)
}

// noOIDC answers a sign-in route when no oidc block is configured.
func (s *Server) noOIDC(w http.ResponseWriter) bool {
	if s.oidc != nil {
		return false
	}
	WriteError(w, http.StatusNotFound, wire.CodeNotFound,
		"sign-in is not configured; add an oidc block to fanin.yaml (docs/user/operation.md) or use the owner token")
	return true
}

// providerDown answers a provider that could not be read.
func (s *Server) providerDown(w http.ResponseWriter, err error) {
	s.cfg.Logger.Warn("oidc provider unreadable", "error", err)
	WriteError(w, http.StatusBadGateway, wire.CodeProviderDown, err.Error())
}

// login starts a sign-in: it remembers state, nonce, PKCE verifier and the return route, then sends the browser
// to the provider.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.noOIDC(w) {
		return
	}
	meta, err := s.oidc.metadata(r.Context())
	if err != nil {
		s.providerDown(w, err)
		return
	}
	state, err1 := randomString(stateBytes)
	nonce, err2 := randomString(stateBytes)
	verifier, err3 := randomString(verifierBytes)
	if err := errors.Join(err1, err2, err3); err != nil {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, err.Error())
		return
	}
	dest, err := s.oidc.authURL(meta, state, nonce, verifier)
	if err != nil {
		s.providerDown(w, err)
		return
	}
	f := flow{State: state, Nonce: nonce, Verifier: verifier, Return: safeReturn(r.URL.Query().Get("return")),
		Expires: s.cfg.Clock.Now().Add(flowTTL).Unix()}
	s.setCookie(w, flowCookie, s.seal(sealFlow, f), flowPath, flowTTL)
	http.Redirect(w, r, dest, http.StatusFound)
}

// refuse answers a sign-in that must not succeed; the flow cookie is spent either way.
func (s *Server) refuse(w http.ResponseWriter, why string) {
	s.cfg.Logger.Warn("oidc sign-in refused", "reason", why)
	s.setCookie(w, flowCookie, "", flowPath, -time.Second)
	WriteError(w, http.StatusForbidden, wire.CodeForbidden, why)
}

// callback finishes a sign-in: it checks the state, redeems the code, verifies the id token and starts the session.
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	if s.noOIDC(w) {
		return
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		s.refuse(w, "the provider refused the sign-in ("+e+"); start again at "+LoginPath)
		return
	}
	f, ok := s.openFlow(r)
	if !ok || subtle.ConstantTimeCompare([]byte(f.State), []byte(q.Get("state"))) != 1 || f.State == "" {
		s.refuse(w, "this sign-in does not belong to this browser or has expired; start again at "+LoginPath)
		return
	}
	code := q.Get("code")
	if code == "" {
		s.refuse(w, "the provider sent no code; start again at "+LoginPath)
		return
	}
	meta, err := s.oidc.metadata(r.Context())
	if err != nil {
		s.providerDown(w, err)
		return
	}
	raw, err := s.oidc.exchange(r.Context(), meta, code, f.Verifier)
	if err != nil {
		s.providerDown(w, err)
		return
	}
	claims, err := s.oidc.verifyIDToken(r.Context(), meta, raw, f.Nonce, s.cfg.Clock.Now())
	if errors.Is(err, ErrBadIDToken) {
		s.refuse(w, err.Error())
		return
	}
	if err != nil {
		s.providerDown(w, err)
		return
	}
	if !s.oidc.allows(claims.Sub, claims.Email, claims.verified()) {
		s.refuse(w, "subject "+claims.Sub+" is not allowed to sign in; add it to oidc.allowed_subjects, or a verified "+
			"email to oidc.allowed_emails, in fanin.yaml")
		return
	}
	user := claims.Sub
	if claims.Email != "" && claims.verified() {
		user = claims.Email
	}
	s.cfg.Logger.Info("oidc sign-in", "user", user)
	s.setCookie(w, flowCookie, "", flowPath, -time.Second)
	s.startSession(w, user)
	http.Redirect(w, r, f.Return, http.StatusFound)
}

// openFlow returns the sign-in this browser started, if its cookie is genuine and not expired.
func (s *Server) openFlow(r *http.Request) (flow, bool) {
	var f flow
	c, err := r.Cookie(flowCookie)
	if err != nil || !s.unseal(sealFlow, c.Value, &f) {
		return flow{}, false
	}
	return f, s.cfg.Clock.Now().Before(time.Unix(f.Expires, 0))
}

// logout drops the session cookie. Sessions are stateless: a copied cookie stays valid until it expires or the
// owner token rotates (docs/dev/adr/0008).
func (s *Server) logout(w http.ResponseWriter, _ *http.Request) {
	s.endSession(w)
	s.endConfirmSession(w)
	w.WriteHeader(http.StatusNoContent)
}

// safeReturn returns target when it is a path on this daemon, else the UI's own page; it may carry a fragment.
func safeReturn(target string) string {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.Contains(target, `\`) {
		return uiPath
	}
	for _, c := range target {
		if c < asciiControl || c == asciiDelete {
			return uiPath
		}
	}
	if u, err := url.Parse(target); err != nil || u.Scheme != "" || u.Host != "" {
		return uiPath
	}
	return target
}
