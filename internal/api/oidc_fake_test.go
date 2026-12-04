package api

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	fakeClientID     = "fanin-ui"
	fakeClientSecret = "fake-client-secret"
	fakeKeyID        = "k1"
	fakeSubject      = "sub-owner"
	fakeRedirect     = "http://fanin.test/auth/callback"
)

// authRequest is what the fake provider remembers of an authorization request until its code is redeemed.
type authRequest struct {
	nonce, challenge, redirect string
}

// fakeIdP is an OIDC provider: discovery, JWKS and a token endpoint that checks PKCE and the client secret.
type fakeIdP struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey
	now func() time.Time

	mu    sync.Mutex
	codes map[string]authRequest
	// claims edits the id token's claims before it is signed; sub, email and email_verified are the defaults.
	claims func(map[string]any)
	// sign edits nothing but the signing key: a token signed with otherKey fails the signature check.
	otherKey *rsa.PrivateKey
	// down makes every endpoint answer 503.
	down bool
	// redirect is the redirect_uri the provider expects; fakeRedirect unless a test changes it.
	redirect string
	// tokenCalls counts the redeemed codes.
	tokenCalls int
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	f := &fakeIdP{t: t, key: key, codes: map[string]authRequest{}, now: time.Now, redirect: fakeRedirect}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", f.discovery)
	mux.HandleFunc("/jwks", f.jwks)
	mux.HandleFunc("/token", f.token)
	f.srv = httptest.NewServer(f.guard(mux))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIdP) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		down := f.down
		f.mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (f *fakeIdP) discovery(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]string{
		"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize",
		"token_endpoint": f.srv.URL + "/token", "jwks_uri": f.srv.URL + "/jwks",
	})
}

func (f *fakeIdP) jwks(w http.ResponseWriter, _ *http.Request) {
	pub := f.key.PublicKey
	WriteJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": fakeKeyID,
		"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes()),
	}}})
}

// authorize plays the browser at the provider: it checks the authorization request in loc (the Location of
// /auth/login) and returns the callback URL the provider redirects to, carrying a fresh code and the state.
func (f *fakeIdP) authorize(loc string) string {
	f.t.Helper()
	u, err := url.Parse(loc)
	if err != nil || !strings.HasPrefix(loc, f.srv.URL+"/authorize?") {
		f.t.Fatalf("login redirected to %q, want the provider's authorization endpoint", loc)
	}
	q := u.Query()
	for k, want := range map[string]string{"response_type": "code", "client_id": fakeClientID,
		"code_challenge_method": "S256", "redirect_uri": f.redirect} {
		if q.Get(k) != want {
			f.t.Errorf("authorization request %s = %q, want %q", k, q.Get(k), want)
		}
	}
	if !strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		f.t.Errorf("scope = %q, want openid in it", q.Get("scope"))
	}
	if q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" {
		f.t.Fatalf("authorization request %q lacks state, nonce or code_challenge", loc)
	}
	code := "code-" + b64([]byte(q.Get("state")))
	f.mu.Lock()
	f.codes[code] = authRequest{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	f.mu.Unlock()
	return q.Get("redirect_uri") + "?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(q.Get("state"))
}

func (f *fakeIdP) token(w http.ResponseWriter, r *http.Request) {
	id, secret, ok := r.BasicAuth()
	if !ok || id != fakeClientID || secret != fakeClientSecret {
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil || r.PostForm.Get("grant_type") != "authorization_code" {
		http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	req, found := f.codes[r.PostForm.Get("code")]
	delete(f.codes, r.PostForm.Get("code"))
	f.tokenCalls++
	claims, other := f.claims, f.otherKey
	f.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !found || r.PostForm.Get("redirect_uri") != req.redirect || b64(sum[:]) != req.challenge {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	now := f.now()
	c := map[string]any{"iss": f.srv.URL, "aud": fakeClientID, "sub": fakeSubject, "email": "owner@example.com",
		"email_verified": true, "nonce": req.nonce, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
	if claims != nil {
		claims(c)
	}
	key := f.key
	if other != nil {
		key = other
	}
	WriteJSON(w, http.StatusOK, map[string]string{"id_token": signJWT(f.t, key, c), "access_token": "x", "token_type": "Bearer"})
}

func (f *fakeIdP) set(fn func(map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims = fn
}

func (f *fakeIdP) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *fakeIdP) redeemed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokenCalls
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func signJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	head, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": fakeKeyID})
	if err != nil {
		t.Fatalf("encode header: %v", err)
	}
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("encode claims: %v", err)
	}
	signing := b64(head) + "." + b64(body)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return signing + "." + b64(sig)
}

func mustKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}
