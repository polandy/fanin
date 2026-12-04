package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrBadOIDC is returned by New for an oidc block that would leave the door open or cannot work.
var ErrBadOIDC = errors.New("api: bad oidc block")

// ErrProvider marks a provider that could not be read; the sign-in answers 502 and never signs anyone in.
var ErrProvider = errors.New("api: identity provider unreadable")

// The sign-in routes; they sit outside /api/v1 and answer redirects, not JSON.
const (
	LoginPath    = "/auth/login"
	CallbackPath = "/auth/callback"
	LogoutPath   = "/auth/logout"
)

const (
	discoveryPath   = "/.well-known/openid-configuration"
	oidcScope       = "openid email"
	providerTimeout = 10 * time.Second
	// maxProviderBody caps what fanind reads from the provider.
	maxProviderBody = 1 << 20
	secretBytes     = 32
)

// OIDC is the sign-in block: the provider, the client registered at it and who may sign in (docs/dev/adr/0008).
type OIDC struct {
	// Issuer is the provider's issuer URL; https, or http for a loopback host.
	Issuer       string
	ClientID     string
	ClientSecret string
	// RedirectURL is the public URL of CallbackPath, as registered at the provider.
	RedirectURL string
	// AllowedSubjects and AllowedEmails name who may sign in; one entry overall is required.
	AllowedSubjects []string
	AllowedEmails   []string
	// Client talks to the provider; nil means a client with a timeout.
	Client *http.Client
}

// oidcClient is the validated block with the provider's cached metadata.
type oidcClient struct {
	cfg      OIDC
	redirect string
	hc       *http.Client

	mu   sync.Mutex
	meta *providerMeta
	keys *keySet
}

type providerMeta struct {
	Issuer   string `json:"issuer"`
	AuthURL  string `json:"authorization_endpoint"`
	TokenURL string `json:"token_endpoint"`
	JWKSURL  string `json:"jwks_uri"`
}

func newOIDCClient(o OIDC) (*oidcClient, error) {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrBadOIDC, fmt.Sprintf(format, a...))
	}
	iss, err := url.Parse(o.Issuer)
	if err != nil || iss.Host == "" || (iss.Scheme != "https" && (iss.Scheme != "http" || !isLoopback(iss.Hostname()))) {
		return nil, bad("issuer %q must be an https URL (http only for a loopback host); set oidc.issuer", o.Issuer)
	}
	if o.ClientID == "" || o.ClientSecret == "" {
		return nil, bad("client id and client secret are required; set oidc.client_id and oidc.client_secret_file")
	}
	red, err := url.Parse(o.RedirectURL)
	if err != nil || red.Host == "" || red.Path != CallbackPath {
		return nil, bad("redirect_url %q must be absolute with the path %s; set oidc.redirect_url", o.RedirectURL, CallbackPath)
	}
	if !anyNonBlank(o.AllowedSubjects) && !anyNonBlank(o.AllowedEmails) {
		return nil, bad("nobody is allowed to sign in; list one entry under oidc.allowed_subjects or oidc.allowed_emails")
	}
	hc := o.Client
	if hc == nil {
		hc = &http.Client{Timeout: providerTimeout}
	}
	return &oidcClient{cfg: o, redirect: o.RedirectURL, hc: hc}, nil
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func anyNonBlank(list []string) bool {
	for _, v := range list {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// allows reports whether the identity may sign in: its subject is listed, or its verified email is.
func (c *oidcClient) allows(sub, email string, verified bool) bool {
	for _, s := range c.cfg.AllowedSubjects {
		if s = strings.TrimSpace(s); s != "" && s == sub {
			return true
		}
	}
	if !verified || email == "" {
		return false
	}
	for _, e := range c.cfg.AllowedEmails {
		if strings.EqualFold(strings.TrimSpace(e), email) {
			return true
		}
	}
	return false
}

func (c *oidcClient) getJSON(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("%w: build GET %s: %w", ErrProvider, rawURL, err)
	}
	return c.doJSON(req, out)
}

func (c *oidcClient) doJSON(req *http.Request, out any) error {
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w", ErrProvider, req.Method, req.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderBody))
	if err != nil {
		return fmt.Errorf("%w: read %s: %w", ErrProvider, req.URL, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %s %s answered %d; check oidc.issuer and the provider", ErrProvider, req.Method, req.URL, resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: decode %s: %w", ErrProvider, req.URL, err)
	}
	return nil
}

// metadata reads the provider's discovery document once and caches it.
func (c *oidcClient) metadata(ctx context.Context) (*providerMeta, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.meta != nil {
		return c.meta, nil
	}
	var m providerMeta
	if err := c.getJSON(ctx, strings.TrimSuffix(c.cfg.Issuer, "/")+discoveryPath, &m); err != nil {
		return nil, err
	}
	if m.Issuer != c.cfg.Issuer || m.AuthURL == "" || m.TokenURL == "" || m.JWKSURL == "" {
		return nil, fmt.Errorf("%w: the discovery document of %s names issuer %q and lacks an endpoint; check oidc.issuer",
			ErrProvider, c.cfg.Issuer, m.Issuer)
	}
	c.meta = &m
	return c.meta, nil
}

// authURL builds the authorization request for one sign-in.
func (c *oidcClient) authURL(m *providerMeta, state, nonce, verifier string) (string, error) {
	u, err := url.Parse(m.AuthURL)
	if err != nil {
		return "", fmt.Errorf("%w: authorization endpoint %q: %w", ErrProvider, m.AuthURL, err)
	}
	sum := sha256.Sum256([]byte(verifier))
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.cfg.ClientID)
	q.Set("redirect_uri", c.redirect)
	q.Set("scope", oidcScope)
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// exchange redeems code at the token endpoint and returns the id token.
func (c *oidcClient) exchange(ctx context.Context, m *providerMeta, code, verifier string) (string, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.redirect},
		"code_verifier": {verifier}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: build token request: %w", ErrProvider, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(c.cfg.ClientID), url.QueryEscape(c.cfg.ClientSecret))
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := c.doJSON(req, &tok); err != nil {
		return "", err
	}
	if tok.IDToken == "" {
		return "", fmt.Errorf("%w: the token answer has no id_token; request the openid scope at the provider", ErrProvider)
	}
	return tok.IDToken, nil
}

// randomString returns n random bytes, base64url encoded.
func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("api: read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
