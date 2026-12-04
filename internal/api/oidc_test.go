package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const deepLink = "/ui/#task/t1"

// browser is a client with a cookie jar that never follows a redirect, so a test reads each hop.
type browser struct {
	t    *testing.T
	base string
	c    *http.Client
}

func newBrowser(t *testing.T, base string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	return &browser{t: t, base: base, c: &http.Client{Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// get requests the path and query of target on the daemon, whatever host target names.
func (b *browser) get(target string, hdr map[string]string) reply {
	b.t.Helper()
	return b.send(http.MethodGet, target, hdr)
}

func (b *browser) send(method, target string, hdr map[string]string) reply {
	b.t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		b.t.Fatalf("parse %q: %v", target, err)
	}
	req, err := http.NewRequestWithContext(b.t.Context(), method, b.base+u.RequestURI(), strings.NewReader(`{}`))
	if err != nil {
		b.t.Fatalf("NewRequest: %v", err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		b.t.Fatalf("read %s: %v", target, err)
	}
	return reply{StatusCode: resp.StatusCode, Header: resp.Header, Body: body}
}

type oidcEnv struct {
	*env
	idp *fakeIdP
	b   *browser
}

func newOIDCEnv(t *testing.T, tweak func(*OIDC)) *oidcEnv {
	t.Helper()
	idp := newFakeIdP(t)
	o := &OIDC{Issuer: idp.srv.URL, ClientID: fakeClientID, ClientSecret: fakeClientSecret, RedirectURL: fakeRedirect,
		AllowedEmails: []string{"owner@example.com"}}
	if tweak != nil {
		tweak(o)
	}
	e := newEnvConfig(t, func(c *Config) {
		c.OIDC = o
		c.Metrics = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("fanin_tasks 1\n")) })
	}, registerCalls(new(int)))
	idp.now = e.clk.Now
	return &oidcEnv{env: e, idp: idp, b: newBrowser(t, e.srv.URL)}
}

// login starts a sign-in for returnTo and plays the provider; it returns the callback's answer.
func (o *oidcEnv) login(t *testing.T, returnTo string) reply {
	t.Helper()
	start := o.b.get(LoginPath+"?return="+url.QueryEscape(returnTo), nil)
	if start.StatusCode != http.StatusFound {
		t.Fatalf("GET %s = %d %s, want a 302 to the provider", LoginPath, start.StatusCode, start.Body)
	}
	return o.b.get(o.idp.authorize(start.Header.Get("Location")), nil)
}

func cookieOf(r reply, name string) *http.Cookie {
	for _, c := range (&http.Response{Header: r.Header}).Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// see SCENARIOS UI-R06: every read needs the owner, /health and the page's own files stay open.
func TestUIR06ReadsNeedAnOwner(t *testing.T) {
	o := newOIDCEnv(t, nil)
	reads := []string{"/api/v1/snapshot", "/api/v1/events", "/api/v1/tasks", "/api/v1/tasks/t1", "/api/v1/questions",
		"/api/v1/wait", "/metrics", "/api/v1/test/open"}
	for _, path := range reads {
		t.Run("GET "+path, func(t *testing.T) {
			if got := o.b.get(path, nil); got.StatusCode != http.StatusUnauthorized || decodeError(t, got).Code != "unauthorized" {
				t.Errorf("without credentials = %d %s, want 401 unauthorized", got.StatusCode, got.Body)
			}
			if got := o.b.get(path, map[string]string{headerAuthorization: "Bearer wrong"}); got.StatusCode != http.StatusUnauthorized {
				t.Errorf("wrong bearer token = %d, want 401", got.StatusCode)
			}
			if got := o.b.get(path, map[string]string{headerAuthorization: "Basic " + ownerToken}); got.StatusCode != http.StatusUnauthorized {
				t.Errorf("a non-bearer header = %d, want 401", got.StatusCode)
			}
		})
	}
	for _, path := range []string{"/api/v1/snapshot", "/api/v1/tasks", "/metrics", "/api/v1/test/open"} {
		if got := o.b.get(path, map[string]string{headerAuthorization: "Bearer " + ownerToken}); got.StatusCode != http.StatusOK {
			t.Errorf("GET %s with the owner token = %d %s, want 200", path, got.StatusCode, got.Body)
		}
	}
	for _, path := range []string{"/api/v1/health", "/api/v1/whoami", uiPath, uiPath + "app.js"} {
		if got := o.b.get(path, nil); got.StatusCode != http.StatusOK {
			t.Errorf("GET %s without credentials = %d, want 200", path, got.StatusCode)
		}
	}
}

// see SCENARIOS UI-R06: the code flow with PKCE ends in a 30-day session cookie and a redirect to the route.
func TestUIR06SignInSetsTheSessionCookie(t *testing.T) {
	o := newOIDCEnv(t, nil)
	done := o.login(t, deepLink)
	if done.StatusCode != http.StatusFound || done.Header.Get("Location") != deepLink {
		t.Fatalf("callback = %d Location %q %s, want a 302 to %q", done.StatusCode, done.Header.Get("Location"), done.Body, deepLink)
	}
	c := cookieOf(done, SessionCookie)
	if c == nil {
		t.Fatalf("callback set no %s cookie", SessionCookie)
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Secure || c.MaxAge != int(SessionTTL/time.Second) {
		t.Errorf("cookie = %+v, want HttpOnly, SameSite=Lax, Path=/, not Secure over http and 30 days", c)
	}
	if strings.Contains(c.Value, ownerToken) {
		t.Errorf("the cookie carries the owner token")
	}
	if got := o.b.get("/api/v1/snapshot", nil); got.StatusCode != http.StatusOK {
		t.Errorf("snapshot with the session = %d %s, want 200", got.StatusCode, got.Body)
	}
	who := o.b.get("/api/v1/whoami", nil)
	for _, want := range []string{`"user":"owner@example.com"`, `"session":true`, `"oidc":true`} {
		if !strings.Contains(string(who.Body), want) {
			t.Errorf("whoami = %s, want %s", who.Body, want)
		}
	}
	if got := o.idp.redeemed(); got != 1 {
		t.Errorf("codes redeemed = %d, want 1", got)
	}
}

// see SCENARIOS UI-R06: both cookies are Secure when the public URL is https.
func TestUIR06CookiesAreSecureOverHTTPS(t *testing.T) {
	const secure = "https://fanin.test/auth/callback"
	o := newOIDCEnv(t, func(c *OIDC) { c.RedirectURL = secure })
	o.idp.redirect = secure
	start := o.b.get(LoginPath, nil)
	flow := cookieOf(start, flowCookie)
	if flow == nil || !flow.Secure || !flow.HttpOnly {
		t.Fatalf("sign-in cookie = %+v, want HttpOnly and Secure under an https redirect_url", flow)
	}
	// The jar never sends a Secure cookie over the test's plain http, so the callback carries it by hand.
	done := o.b.get(o.idp.authorize(start.Header.Get("Location")), map[string]string{"Cookie": flow.Name + "=" + flow.Value})
	if c := cookieOf(done, SessionCookie); c == nil || !c.Secure || !c.HttpOnly {
		t.Errorf("session cookie = %+v, want HttpOnly and Secure under an https redirect_url", c)
	}
}

// see SCENARIOS UI-R06: the event stream works with the cookie and not without it.
func TestUIR06EventStreamWithCookie(t *testing.T) {
	o := newOIDCEnv(t, nil)
	if got := o.b.get("/api/v1/events", nil); got.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stream without a session = %d, want 401", got.StatusCode)
	}
	o.login(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.srv.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	u, _ := url.Parse(o.srv.URL)
	for _, c := range o.b.c.Jar.Cookies(u) {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET events: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream with the session = %d %s, want 200 text/event-stream", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	o.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "first", Shape: model.ShapePR})
	})
	buf := make([]byte, 64)
	if n, err := resp.Body.Read(buf); err != nil || n == 0 {
		t.Errorf("read the first event: %d bytes, %v", n, err)
	}
}

// see SCENARIOS UI-R06: a callback that does not belong to the sign-in this browser started is refused.
func TestUIR06StateAndNonceMismatchAreRefused(t *testing.T) {
	t.Run("state of another sign-in", func(t *testing.T) {
		o := newOIDCEnv(t, nil)
		start := o.b.get(LoginPath, nil)
		cb := o.idp.authorize(start.Header.Get("Location"))
		before, _, _ := strings.Cut(cb, "&state=")
		cb = before + "&state=forged"
		got := o.b.get(cb, nil)
		if got.StatusCode != http.StatusForbidden || cookieOf(got, SessionCookie) != nil {
			t.Errorf("forged state = %d %s, want 403 and no session", got.StatusCode, got.Body)
		}
		if o.idp.redeemed() != 0 {
			t.Errorf("the code was redeemed despite the state mismatch")
		}
	})
	t.Run("callback without a started sign-in", func(t *testing.T) {
		o := newOIDCEnv(t, nil)
		start := o.b.get(LoginPath, nil)
		cb := o.idp.authorize(start.Header.Get("Location"))
		other := newBrowser(t, o.srv.URL)
		if got := other.get(cb, nil); got.StatusCode != http.StatusForbidden || cookieOf(got, SessionCookie) != nil {
			t.Errorf("callback in a browser that never started = %d %s, want 403 and no session", got.StatusCode, got.Body)
		}
	})
	t.Run("nonce of another request", func(t *testing.T) {
		o := newOIDCEnv(t, nil)
		o.idp.set(func(c map[string]any) { c["nonce"] = "replayed" })
		got := o.login(t, "")
		if got.StatusCode != http.StatusForbidden || cookieOf(got, SessionCookie) != nil {
			t.Errorf("wrong nonce = %d %s, want 403 and no session", got.StatusCode, got.Body)
		}
	})
	t.Run("provider error", func(t *testing.T) {
		o := newOIDCEnv(t, nil)
		o.b.get(LoginPath, nil)
		if got := o.b.get(CallbackPath+"?error=access_denied", nil); got.StatusCode != http.StatusForbidden {
			t.Errorf("error callback = %d, want 403", got.StatusCode)
		}
	})
}

// see SCENARIOS UI-R06: only the configured subject or verified email signs in.
func TestUIR06DisallowedIdentityIsRefused(t *testing.T) {
	tests := []struct {
		name   string
		tweak  func(*OIDC)
		claims func(map[string]any)
		want   int
	}{
		{"email allowed", nil, nil, http.StatusFound},
		{"subject allowed", func(o *OIDC) { o.AllowedEmails, o.AllowedSubjects = nil, []string{fakeSubject} }, nil, http.StatusFound},
		{"other subject", func(o *OIDC) { o.AllowedEmails, o.AllowedSubjects = nil, []string{fakeSubject} },
			func(c map[string]any) { c["sub"] = "stranger" }, http.StatusForbidden},
		{"other email", nil, func(c map[string]any) { c["email"] = "stranger@example.com" }, http.StatusForbidden},
		{"unverified email", nil, func(c map[string]any) { c["email_verified"] = false }, http.StatusForbidden},
		{"no email claim", nil, func(c map[string]any) { delete(c, "email") }, http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := newOIDCEnv(t, tc.tweak)
			o.idp.set(tc.claims)
			got := o.login(t, "")
			if got.StatusCode != tc.want {
				t.Fatalf("callback = %d %s, want %d", got.StatusCode, got.Body, tc.want)
			}
			if signed := cookieOf(got, SessionCookie) != nil; signed != (tc.want == http.StatusFound) {
				t.Errorf("session cookie set = %v for status %d", signed, got.StatusCode)
			}
			if tc.want == http.StatusForbidden && o.b.get("/api/v1/snapshot", nil).StatusCode != http.StatusUnauthorized {
				t.Errorf("a refused identity can read the snapshot")
			}
		})
	}
}

// see SCENARIOS UI-R06: an id token that fails its checks never signs anyone in.
func TestUIR06BadIDTokenIsRefused(t *testing.T) {
	tests := []struct {
		name   string
		claims func(map[string]any)
	}{
		{"wrong issuer", func(c map[string]any) { c["iss"] = "https://evil.example" }},
		{"wrong audience", func(c map[string]any) { c["aud"] = "another-client" }},
		{"audience list without the client", func(c map[string]any) { c["aud"] = []string{"a", "b"} }},
		{"expired", func(c map[string]any) { c["exp"] = t0.Add(-time.Minute).Unix() }},
		{"no subject", func(c map[string]any) { delete(c, "sub") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := newOIDCEnv(t, nil)
			o.idp.set(tc.claims)
			if got := o.login(t, ""); got.StatusCode != http.StatusForbidden || cookieOf(got, SessionCookie) != nil {
				t.Errorf("callback = %d %s, want 403 and no session", got.StatusCode, got.Body)
			}
		})
	}
	t.Run("signed with another key", func(t *testing.T) {
		o := newOIDCEnv(t, nil)
		o.idp.mu.Lock()
		o.idp.otherKey = mustKey(t)
		o.idp.mu.Unlock()
		if got := o.login(t, ""); got.StatusCode != http.StatusForbidden || cookieOf(got, SessionCookie) != nil {
			t.Errorf("callback = %d %s, want 403 and no session", got.StatusCode, got.Body)
		}
	})
}

// see SCENARIOS UI-R06: an unreadable provider is an error, never a sign-in.
func TestUIR06ProviderDownFailsClosed(t *testing.T) {
	o := newOIDCEnv(t, nil)
	o.idp.setDown(true)
	if got := o.b.get(LoginPath, nil); got.StatusCode != http.StatusBadGateway {
		t.Errorf("login with the provider down = %d %s, want 502", got.StatusCode, got.Body)
	}
	o.idp.setDown(false)
	start := o.b.get(LoginPath, nil)
	cb := o.idp.authorize(start.Header.Get("Location"))
	o.idp.setDown(true)
	if got := o.b.get(cb, nil); got.StatusCode != http.StatusBadGateway || cookieOf(got, SessionCookie) != nil {
		t.Errorf("callback with the token endpoint down = %d %s, want 502 and no session", got.StatusCode, got.Body)
	}
}

// see SCENARIOS UI-R06: an expired session is a 401; signing in again returns to the exact route.
func TestUIR06ExpiredSessionReturnsToTheRoute(t *testing.T) {
	o := newOIDCEnv(t, nil)
	o.login(t, "")
	o.clk.Advance(SessionTTL + time.Minute)
	if got := o.b.get("/api/v1/snapshot", nil); got.StatusCode != http.StatusUnauthorized {
		t.Fatalf("snapshot after 30 days = %d, want 401", got.StatusCode)
	}
	done := o.login(t, deepLink)
	if done.StatusCode != http.StatusFound || done.Header.Get("Location") != deepLink {
		t.Errorf("sign-in again = %d Location %q, want a 302 back to %q", done.StatusCode, done.Header.Get("Location"), deepLink)
	}
	if got := o.b.get("/api/v1/snapshot", nil); got.StatusCode != http.StatusOK {
		t.Errorf("snapshot after signing in again = %d, want 200", got.StatusCode)
	}
}

// see SCENARIOS UI-R06: a return target outside the daemon's own paths falls back to the UI.
func TestUIR06ReturnTargetStaysOnTheDaemon(t *testing.T) {
	for _, bad := range []string{"https://evil.example/", "//evil.example/", "/\\evil.example", "javascript:alert(1)", "ui/"} {
		t.Run(bad, func(t *testing.T) {
			o := newOIDCEnv(t, nil)
			if got := o.login(t, bad); got.Header.Get("Location") != uiPath {
				t.Errorf("return %q led to %q, want %q", bad, got.Header.Get("Location"), uiPath)
			}
		})
	}
}

// see SCENARIOS UI-R06: a session in use is renewed, so the 30 days run from the last use.
func TestUIR06SessionIsRenewedOnUse(t *testing.T) {
	o := newOIDCEnv(t, nil)
	o.login(t, "")
	o.clk.Advance(24 * time.Hour)
	renewed := o.b.get("/api/v1/snapshot", nil)
	c := cookieOf(renewed, SessionCookie)
	if renewed.StatusCode != http.StatusOK || c == nil || c.MaxAge != int(SessionTTL/time.Second) {
		t.Fatalf("use after a day = %d, cookie %+v, want 200 and a fresh 30-day cookie", renewed.StatusCode, c)
	}
	o.clk.Advance(SessionTTL - time.Hour)
	if got := o.b.get("/api/v1/snapshot", nil); got.StatusCode != http.StatusOK {
		t.Errorf("use 30 days after the first sign-in but within 30 of the last use = %d, want 200", got.StatusCode)
	}
}

// see SCENARIOS UI-R06: a command with the session acts for the signed-in user and refuses another site.
func TestUIR06CommandWithSession(t *testing.T) {
	o := newOIDCEnv(t, nil)
	if got := o.b.send(http.MethodPost, "/api/v1/test/echo", nil); got.StatusCode != http.StatusUnauthorized {
		t.Fatalf("command without a session = %d, want 401", got.StatusCode)
	}
	o.login(t, "")
	if got := o.b.send(http.MethodPost, "/api/v1/test/echo", map[string]string{"Sec-Fetch-Site": "cross-site"}); got.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site command with the session = %d, want 403", got.StatusCode)
	}
	if got := o.b.send(http.MethodPost, "/api/v1/test/echo", map[string]string{"Sec-Fetch-Site": "same-origin"}); got.StatusCode != http.StatusOK {
		t.Errorf("same-origin command with the session = %d %s, want 200", got.StatusCode, got.Body)
	}
	if got := o.b.send(http.MethodPost, "/api/v1/test/echo", map[string]string{headerAuthorization: "Bearer wrong"}); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token with a valid session = %d, want 401 (a wrong token is never rescued)", got.StatusCode)
	}
}

// see SCENARIOS UI-R06: a cookie whose payload or signature was touched is no session.
func TestUIR06ForgedSessionIsRefused(t *testing.T) {
	o := newOIDCEnv(t, nil)
	o.login(t, "")
	u, _ := url.Parse(o.srv.URL)
	payload, sig, _ := strings.Cut(o.b.c.Jar.Cookies(u)[0].Value, ".")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	longer := base64.RawURLEncoding.EncodeToString(bytes.Replace(raw, []byte(`"owner@example.com"`), []byte(`"stranger@example.com"`), 1))
	for name, value := range map[string]string{"edited payload": longer + "." + sig, "cut signature": payload + "." + sig[:10],
		"garbage": "x.y", "empty payload": ".", "no dot": payload} {
		got := newBrowser(t, o.srv.URL).get("/api/v1/snapshot", map[string]string{"Cookie": SessionCookie + "=" + value})
		if got.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", name, got.StatusCode)
		}
	}
}

// see SCENARIOS UI-R06: sign-out clears the cookie.
func TestUIR06SignOutClearsTheCookie(t *testing.T) {
	o := newOIDCEnv(t, nil)
	o.login(t, "")
	out := o.b.send(http.MethodPost, LogoutPath, nil)
	c := cookieOf(out, SessionCookie)
	if out.StatusCode != http.StatusNoContent || c == nil || c.MaxAge >= 0 {
		t.Fatalf("sign-out = %d, cookie %+v, want 204 and an expired cookie", out.StatusCode, c)
	}
	if got := o.b.get("/api/v1/snapshot", nil); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("snapshot after sign-out = %d, want 401", got.StatusCode)
	}
}

// see SCENARIOS UI-R06: the owner token keeps working beside OIDC, and without the oidc block sign-in is off.
func TestUIR06BearerTokenAndNoOIDC(t *testing.T) {
	e := newEnv(t)
	if got := e.do(t, http.MethodGet, "/api/v1/snapshot", "", nil); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("snapshot without a token and without oidc = %d, want 401", got.StatusCode)
	}
	if got := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil); got.StatusCode != http.StatusOK {
		t.Errorf("snapshot with the owner token = %d, want 200", got.StatusCode)
	}
	if got := e.do(t, http.MethodGet, LoginPath, "", nil); got.StatusCode != http.StatusNotFound {
		t.Errorf("login without an oidc block = %d, want 404", got.StatusCode)
	}
	who := e.do(t, http.MethodGet, "/api/v1/whoami", ownerToken, nil)
	if !strings.Contains(string(who.Body), `"user":"owner"`) || strings.Contains(string(who.Body), `"oidc"`) {
		t.Errorf("whoami with the owner token and no oidc = %s, want user owner and no oidc", who.Body)
	}
}

// see SCENARIOS UI-R06: New refuses an oidc block that would leave the door open or cannot work.
func TestUIR06NewRefusesABadOIDCBlock(t *testing.T) {
	good := OIDC{Issuer: "https://id.example.com", ClientID: "c", ClientSecret: "s",
		RedirectURL: "https://fanin.example.com/auth/callback", AllowedEmails: []string{"a@b.c"}}
	tests := []struct {
		name string
		edit func(*OIDC)
		ok   bool
	}{
		{"good", func(*OIDC) {}, true},
		{"loopback http issuer", func(o *OIDC) { o.Issuer = "http://127.0.0.1:9000" }, true},
		{"no one allowed", func(o *OIDC) { o.AllowedEmails = nil }, false},
		{"blank allowed entry", func(o *OIDC) { o.AllowedEmails = []string{" "} }, false},
		{"http issuer", func(o *OIDC) { o.Issuer = "http://id.example.com" }, false},
		{"no issuer", func(o *OIDC) { o.Issuer = "" }, false},
		{"no client id", func(o *OIDC) { o.ClientID = "" }, false},
		{"no secret", func(o *OIDC) { o.ClientSecret = "" }, false},
		{"relative redirect", func(o *OIDC) { o.RedirectURL = "/auth/callback" }, false},
		{"redirect elsewhere", func(o *OIDC) { o.RedirectURL = "https://fanin.example.com/cb" }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := good
			tc.edit(&o)
			reg := NewRegistry()
			RegisterBuiltins(reg)
			_, err := New(Config{Source: nil, OwnerToken: ownerToken, Registry: reg, OIDC: &o, Clock: clock.NewManual(t0)})
			if tc.ok && err != nil {
				t.Errorf("New: %v, want it to accept the block", err)
			}
			if !tc.ok && !errors.Is(err, ErrBadOIDC) {
				t.Errorf("New = %v, want ErrBadOIDC", err)
			}
		})
	}
}

// headerAuthorization is the request header that carries a bearer token.
const headerAuthorization = "Authorization"
