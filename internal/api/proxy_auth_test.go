package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	proxyUserHeader = "Remote-User"
	proxyUser       = "alice"
	pausePath       = "/api/v1/projects/" + projAlpha + "/pause"
	whoamiPath      = "/api/v1/whoami"
)

var (
	// loopback is the peer of every test request: httptest serves on 127.0.0.1.
	loopback = netip.MustParsePrefix("127.0.0.1/32")
	// elsewhere is a documentation address no test request comes from.
	elsewhere = netip.MustParsePrefix("192.0.2.10/32")
)

// newProxyEnv serves the API with the owner channel over a real store; tp nil leaves proxy auth off.
func newProxyEnv(t *testing.T, tp *TrustedProxy) *env {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Owner: owner.New(st, &recordingDeliverer{}, nil), TrustedProxy: tp})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{st: st, srv: srv, reg: reg}
}

const (
	proxySecretHeader = "X-Proxy-Secret"
	proxySecret       = "s3cret-from-the-proxy"
)

func trustingWithSecret(p netip.Prefix) *TrustedProxy {
	tp := trusting(p)
	tp.SecretHeader, tp.Secret = proxySecretHeader, proxySecret
	return tp
}

func trusting(p netip.Prefix) *TrustedProxy {
	return &TrustedProxy{Prefixes: []netip.Prefix{p}, UserHeader: proxyUserHeader}
}

// pauseActors returns the actor of each project_paused event.
func (e *env) pauseActors(t *testing.T) []string {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatalf("EventsAfter: %v", err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventProjectPaused {
			out = append(out, ev.Actor)
		}
	}
	return out
}

func TestProxyAuthAcceptsATrustedPeerWithTheUserHeader(t *testing.T) {
	t.Run("PA-2_command_without_a_token_records_the_user", func(t *testing.T) {
		e := newProxyEnv(t, trusting(loopback))
		resp := e.do(t, http.MethodPost, pausePath, "", map[string]string{proxyUserHeader: proxyUser})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d (%s), want 200", resp.StatusCode, resp.Body)
		}
		if got := e.pauseActors(t); len(got) != 1 || got[0] != proxyUser {
			t.Errorf("actors = %q, want [%q]", got, proxyUser)
		}
	})
	t.Run("PA-2_same_origin_browser_call_is_accepted", func(t *testing.T) {
		e := newProxyEnv(t, trusting(loopback))
		resp := e.do(t, http.MethodPost, pausePath, "", map[string]string{proxyUserHeader: proxyUser,
			secFetchSite: secFetchSameOrigin})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d (%s), want 200", resp.StatusCode, resp.Body)
		}
	})
	t.Run("PA-4_the_owner_token_still_works_and_records_the_owner", func(t *testing.T) {
		e := newProxyEnv(t, trusting(elsewhere))
		resp := e.do(t, http.MethodPost, pausePath, ownerToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d (%s), want 200", resp.StatusCode, resp.Body)
		}
		if got := e.pauseActors(t); len(got) != 1 || got[0] != model.ActorOwner {
			t.Errorf("actors = %q, want [%q]", got, model.ActorOwner)
		}
	})
}

// TestProxyAuthRefusals: a command that is not vouched for changes nothing, see SCENARIOS PA-3, PA-4.
func TestProxyAuthRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tp     *TrustedProxy
		hdr    map[string]string
		token  string
		status int
		code   string
	}{
		{"PA-3_trusted_peer_without_the_header", trusting(loopback), nil, "", http.StatusUnauthorized,
			wire.CodeUnauthorized},
		{"PA-3_trusted_peer_with_a_blank_header", trusting(loopback), map[string]string{proxyUserHeader: "   "}, "",
			http.StatusUnauthorized, wire.CodeUnauthorized},
		{"PA-3_trusted_peer_with_another_header", trusting(loopback), map[string]string{"X-Forwarded-User": proxyUser},
			"", http.StatusUnauthorized, wire.CodeUnauthorized},
		{"PA-3_untrusted_peer_with_the_header", trusting(elsewhere), map[string]string{proxyUserHeader: proxyUser}, "",
			http.StatusUnauthorized, wire.CodeUnauthorized},
		{"PA-3_forwarded_for_does_not_make_a_peer_trusted", trusting(elsewhere), map[string]string{
			proxyUserHeader: proxyUser, "X-Forwarded-For": elsewhere.Addr().String(),
			"X-Real-IP": elsewhere.Addr().String()}, "", http.StatusUnauthorized, wire.CodeUnauthorized},
		{"PA-3_block_off_refuses_the_header", nil, map[string]string{proxyUserHeader: proxyUser}, "",
			http.StatusUnauthorized, wire.CodeUnauthorized},
		{"PA-3_wrong_token_is_not_rescued_by_the_header", trusting(loopback),
			map[string]string{proxyUserHeader: proxyUser}, "wrong", http.StatusUnauthorized, wire.CodeUnauthorized},
		{"PA-3_cross_site_browser_call_is_refused", trusting(loopback),
			map[string]string{proxyUserHeader: proxyUser, secFetchSite: "cross-site"}, "", http.StatusForbidden,
			wire.CodeForbidden},
		{"PA-3_same_site_browser_call_is_refused", trusting(loopback),
			map[string]string{proxyUserHeader: proxyUser, secFetchSite: "same-site"}, "", http.StatusForbidden,
			wire.CodeForbidden},
		{"PA-4_webhook_headers_stay_refused_on_a_command", trusting(loopback),
			map[string]string{proxyUserHeader: proxyUser, intake.HeaderGitHubEvent: "push"}, "", http.StatusForbidden,
			wire.CodeForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newProxyEnv(t, tc.tp)
			resp := e.do(t, http.MethodPost, pausePath, tc.token, tc.hdr)
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d (%s), want %d", resp.StatusCode, resp.Body, tc.status)
			}
			if got := decodeError(t, resp); got.Code != tc.code {
				t.Errorf("code = %q, want %q", got.Code, tc.code)
			}
			paused, err := e.st.PausedProjects(context.Background())
			if err != nil {
				t.Fatalf("PausedProjects: %v", err)
			}
			if len(paused) != 0 || len(e.pauseActors(t)) != 0 {
				t.Errorf("paused = %q, actors = %q; a refused command changed the store", paused, e.pauseActors(t))
			}
		})
	}
}

func TestProxyAuthLeavesRunAndWebhookRoutes(t *testing.T) {
	hdr := map[string]string{proxyUserHeader: proxyUser}
	t.Run("PA-4_run_endpoint_still_needs_the_run_token", func(t *testing.T) {
		e := newProxyEnv(t, trusting(loopback))
		resp := e.do(t, http.MethodPost, "/api/v1/runs/r1/report", "", hdr)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d (%s), want 401", resp.StatusCode, resp.Body)
		}
	})
	t.Run("PA-4_webhook_route_answers_as_without_proxy_auth", func(t *testing.T) {
		off := newProxyEnv(t, nil).do(t, http.MethodPost, "/api/v1/webhooks/nope", "", nil)
		on := newProxyEnv(t, trusting(loopback)).do(t, http.MethodPost, "/api/v1/webhooks/nope", "", hdr)
		if on.StatusCode != off.StatusCode || on.StatusCode != http.StatusNotFound {
			t.Errorf("status with proxy auth = %d, without = %d; want both 404", on.StatusCode, off.StatusCode)
		}
	})
}

// see SCENARIOS PA-5: whoami names the proxy user only behind a trusted proxy; scripts/render/auth.test.js and
// app-requests.test.js drive the page that reads it.
func TestWhoAmI(t *testing.T) {
	for _, tc := range []struct {
		name string
		tp   *TrustedProxy
		hdr  map[string]string
		want wire.WhoAmI
	}{
		{"PA-5_trusted_peer_with_the_header_names_the_user", trusting(loopback),
			map[string]string{proxyUserHeader: proxyUser}, wire.WhoAmI{ProxyUser: proxyUser, User: proxyUser}},
		{"PA-5_trusted_peer_without_the_header", trusting(loopback), nil, wire.WhoAmI{}},
		{"PA-5_untrusted_peer", trusting(elsewhere), map[string]string{proxyUserHeader: proxyUser}, wire.WhoAmI{}},
		{"PA-5_block_off", nil, map[string]string{proxyUserHeader: proxyUser}, wire.WhoAmI{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := newProxyEnv(t, tc.tp).do(t, http.MethodGet, whoamiPath, "", tc.hdr)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d (%s), want 200", resp.StatusCode, resp.Body)
			}
			var got wire.WhoAmI
			if err := json.Unmarshal(resp.Body, &got); err != nil {
				t.Fatalf("decode %s: %v", resp.Body, err)
			}
			if got != tc.want {
				t.Errorf("whoami = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestNewRefusesABadTrustedProxy(t *testing.T) {
	for _, tc := range []struct {
		name string
		tp   TrustedProxy
	}{
		{"PA-1_no_prefixes", TrustedProxy{UserHeader: proxyUserHeader}},
		{"PA-1_ipv4_any", TrustedProxy{Prefixes: []netip.Prefix{elsewhere, netip.MustParsePrefix("0.0.0.0/0")},
			UserHeader: proxyUserHeader}},
		{"PA-1_ipv6_any", TrustedProxy{Prefixes: []netip.Prefix{netip.MustParsePrefix("::/0")},
			UserHeader: proxyUserHeader}},
		{"PA-1_invalid_prefix", TrustedProxy{Prefixes: []netip.Prefix{{}}, UserHeader: proxyUserHeader}},
		{"PA-1_no_user_header", TrustedProxy{Prefixes: []netip.Prefix{elsewhere}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(Config{Source: storetest.Open(t, clock.NewManual(t0)), OwnerToken: ownerToken,
				Clock: clock.NewManual(t0), Registry: NewRegistry(), TrustedProxy: &tc.tp})
			if !errors.Is(err, ErrBadTrustedProxy) {
				t.Errorf("New = %v, want ErrBadTrustedProxy", err)
			}
		})
	}
}

// TestProxySecret: with a secret configured, peer, user and secret must all match, see SCENARIOS PA-6.
func TestProxySecret(t *testing.T) {
	user := map[string]string{proxyUserHeader: proxyUser}
	with := func(secret string) map[string]string {
		return map[string]string{proxyUserHeader: proxyUser, proxySecretHeader: secret}
	}
	for _, tc := range []struct {
		name string
		tp   *TrustedProxy
		hdr  map[string]string
	}{
		{"PA-6_right_peer_and_user_without_the_secret", trustingWithSecret(loopback), user},
		{"PA-6_blank_secret", trustingWithSecret(loopback), with("")},
		{"PA-6_wrong_secret", trustingWithSecret(loopback), with("wrong")},
		{"PA-6_prefix_of_the_secret", trustingWithSecret(loopback), with(proxySecret[:5])},
		{"PA-6_secret_from_a_peer_outside_the_cidrs", trustingWithSecret(elsewhere), with(proxySecret)},
		{"PA-6_secret_without_the_user", trustingWithSecret(loopback), map[string]string{proxySecretHeader: proxySecret}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newProxyEnv(t, tc.tp)
			resp := e.do(t, http.MethodPost, pausePath, "", tc.hdr)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d (%s), want 401", resp.StatusCode, resp.Body)
			}
			if got := e.pauseActors(t); len(got) != 0 {
				t.Errorf("actors = %q; a refused command changed the store", got)
			}
		})
	}
	t.Run("PA-6_whoami_names_no_user_without_the_secret", func(t *testing.T) {
		e := newProxyEnv(t, trustingWithSecret(loopback))
		resp := e.do(t, http.MethodGet, whoamiPath, "", with("wrong"))
		var got wire.WhoAmI
		if err := json.Unmarshal(resp.Body, &got); err != nil {
			t.Fatalf("decode %s: %v", resp.Body, err)
		}
		if got != (wire.WhoAmI{}) {
			t.Errorf("whoami = %+v, want empty", got)
		}
	})
	t.Run("PA-6_a_refusal_is_logged_without_the_value", func(t *testing.T) {
		logs := &bytes.Buffer{}
		st := storetest.Open(t, clock.NewManual(t0))
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
			Projects: fixed(configured), Owner: owner.New(st, &recordingDeliverer{}, nil),
			TrustedProxy: trustingWithSecret(loopback), Logger: slog.New(slog.NewTextHandler(logs, nil))})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		e := &env{st: st, srv: srv, reg: reg}
		e.do(t, http.MethodPost, pausePath, "", with("wrong-value-9"))
		out := logs.String()
		if !strings.Contains(out, proxySecretHeader) {
			t.Errorf("log %q does not name the header %s", out, proxySecretHeader)
		}
		for _, leak := range []string{"wrong-value-9", proxySecret} {
			if strings.Contains(out, leak) {
				t.Errorf("log %q leaks %q", out, leak)
			}
		}
	})
	t.Run("PA-6_the_owner_token_still_works", func(t *testing.T) {
		e := newProxyEnv(t, trustingWithSecret(loopback))
		resp := e.do(t, http.MethodPost, pausePath, ownerToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d (%s), want 200", resp.StatusCode, resp.Body)
		}
	})
	t.Run("PA-6_right_peer_user_and_secret_is_accepted", func(t *testing.T) {
		e := newProxyEnv(t, trustingWithSecret(loopback))
		resp := e.do(t, http.MethodPost, pausePath, "", with(proxySecret))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d (%s), want 200", resp.StatusCode, resp.Body)
		}
		if got := e.pauseActors(t); len(got) != 1 || got[0] != proxyUser {
			t.Errorf("actors = %q, want [%q]", got, proxyUser)
		}
	})
}

func TestNewRefusesAHalfSetProxySecret(t *testing.T) {
	for _, tc := range []struct{ name, header, secret string }{
		{"PA-6_header_without_secret", proxySecretHeader, ""},
		{"PA-6_secret_without_header", "", proxySecret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tp := trusting(elsewhere)
			tp.SecretHeader, tp.Secret = tc.header, tc.secret
			_, err := New(Config{Source: storetest.Open(t, clock.NewManual(t0)), OwnerToken: ownerToken,
				Clock: clock.NewManual(t0), Registry: NewRegistry(), TrustedProxy: tp})
			if !errors.Is(err, ErrBadTrustedProxy) {
				t.Errorf("New = %v, want ErrBadTrustedProxy", err)
			}
		})
	}
}
