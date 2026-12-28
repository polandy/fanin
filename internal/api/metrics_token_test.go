package api

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
)

const (
	metricsToken   = "metrics-token-0123456789-abcdefghijk"
	metricsEnvName = "FANIN_METRICS_TOKEN"
	metricsPattern = "GET /metrics"
	metricsPath    = "/metrics"
	metricsBody    = "fanin_tasks 1\n"
)

// newMetricsEnv is a server with a metrics source and token as its metrics token.
func newMetricsEnv(t *testing.T, token string, set ...func(*Config)) *env {
	t.Helper()
	return newEnvConfig(t, func(c *Config) {
		c.QueueToken, c.ConfirmToken = queueToken, confirmToken
		c.MetricsToken = config.MetricsToken{Env: metricsEnvName, Value: token}
		c.Metrics = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(metricsBody)) })
		for _, f := range set {
			f(c)
		}
	})
}

// see SCENARIOS OB-47: who reads /metrics with and without a configured metrics token.
func TestOB47MetricsTokenOnMetrics(t *testing.T) {
	for _, tc := range []struct {
		name, configured, sent string
		want                   int
	}{
		{"the_metrics_token", metricsToken, metricsToken, http.StatusOK},
		{"the_owner_token", metricsToken, ownerToken, http.StatusOK},
		{"a_wrong_token", metricsToken, wrongToken, http.StatusUnauthorized},
		{"a_prefix_of_the_token", metricsToken, metricsToken[:4], http.StatusUnauthorized},
		{"the_queue_token", metricsToken, queueToken, http.StatusUnauthorized},
		{"the_confirm_token", metricsToken, confirmToken, http.StatusUnauthorized},
		{"without_a_token", metricsToken, "", http.StatusUnauthorized},
		{"unconfigured_a_token", "", metricsToken, http.StatusUnauthorized},
		{"unconfigured_without_a_token", "", "", http.StatusUnauthorized},
		{"unconfigured_the_owner_token", "", ownerToken, http.StatusOK},
	} {
		t.Run("OB-47_"+tc.name, func(t *testing.T) {
			got := newMetricsEnv(t, tc.configured).do(t, http.MethodGet, metricsPath, tc.sent, nil)
			if got.StatusCode != tc.want {
				t.Fatalf("GET %s = %d %s, want %d", metricsPath, got.StatusCode, got.Body, tc.want)
			}
			if ok := string(got.Body) == metricsBody; ok != (tc.want == http.StatusOK) {
				t.Errorf("GET %s body = %q; want the metrics only on a 200", metricsPath, got.Body)
			}
		})
	}
	t.Run("OB-47_an_empty_bearer_never_matches_an_unset_token", func(t *testing.T) {
		e := newMetricsEnv(t, "")
		for _, hdr := range []string{bearerPrefix, strings.TrimSpace(bearerPrefix)} {
			got := e.do(t, http.MethodGet, metricsPath, "", map[string]string{headerAuthorization: hdr})
			if got.StatusCode != http.StatusUnauthorized {
				t.Errorf("Authorization %q = %d, want 401", hdr, got.StatusCode)
			}
		}
	})
}

// see SCENARIOS OB-47: on every other registered route the metrics token is worth as much as an unknown one.
func TestOB47MetricsTokenOpensNoOtherRoute(t *testing.T) {
	e := newMetricsEnv(t, metricsToken)
	reads, commands := 0, 0
	for _, rt := range e.reg.Routes() {
		if rt.Pattern == metricsPattern {
			continue
		}
		if rt.Auth == AuthMetrics {
			t.Errorf("%s has AuthMetrics; the metrics token opens %s only", rt.Pattern, metricsPattern)
		}
		method, path, _ := strings.Cut(rt.Pattern, " ")
		path = pathParam.ReplaceAllString(path, "x")
		t.Run("OB-47_"+rt.Pattern, func(t *testing.T) {
			got := e.do(t, method, path, metricsToken, nil)
			switch rt.Auth {
			case AuthPublic, AuthRun, AuthWebhook:
				stranger := e.do(t, method, path, wrongToken, nil)
				if got.StatusCode != stranger.StatusCode || !bytes.Equal(got.Body, stranger.Body) {
					t.Errorf("metrics token = %d %s, unknown token = %d %s; want the same answer", got.StatusCode, got.Body,
						stranger.StatusCode, stranger.Body)
				}
			default:
				if got.StatusCode != http.StatusUnauthorized {
					t.Errorf("metrics token = %d, want 401", got.StatusCode)
				}
			}
		})
		switch {
		case rt.Auth == AuthPublic:
		case isCommand(rt.Pattern):
			commands++
		default:
			reads++
		}
	}
	if reads == 0 || commands == 0 {
		t.Fatalf("checked %d guarded reads and %d commands, want both", reads, commands)
	}
	if got := routeAuth(e.reg, metricsPattern); got != AuthMetrics {
		t.Errorf("%s Auth = %v, want AuthMetrics", metricsPattern, got)
	}
}

// see SCENARIOS OB-47: a metrics token that is also another token stops the start, and the error does not hold it.
func TestOB47NewRefusesASharedMetricsToken(t *testing.T) {
	for name, set := range map[string]func(*Config){
		tierOwner:   func(c *Config) { c.MetricsToken.Value = ownerToken },
		tierQueue:   func(c *Config) { c.MetricsToken.Value, c.QueueToken = queueToken, queueToken },
		tierConfirm: func(c *Config) { c.MetricsToken.Value, c.ConfirmToken = confirmToken, confirmToken },
		"proxy": func(c *Config) {
			c.TrustedProxy = &TrustedProxy{Prefixes: []netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")},
				UserHeader: "X-User", SecretHeader: "X-Proxy-Secret", Secret: metricsToken}
			c.MetricsToken.Value, c.MetricsToken.Others = metricsToken, map[string]string{"PROXY_SECRET": metricsToken}
		},
	} {
		t.Run("OB-47_the_"+name+"_token", func(t *testing.T) {
			reg := NewRegistry()
			RegisterBuiltins(reg)
			cfg := Config{OwnerToken: ownerToken, Registry: reg, MetricsToken: config.MetricsToken{Env: metricsEnvName}}
			set(&cfg)
			_, err := New(cfg)
			if !errors.Is(err, config.ErrMetricsTokenShared) {
				t.Fatalf("New = %v, want config.ErrMetricsTokenShared", err)
			}
			if !strings.Contains(err.Error(), metricsEnvName) || strings.Contains(err.Error(), cfg.MetricsToken.Value) {
				t.Errorf("New = %q, want it to name the variable and not the token", err)
			}
		})
	}
}

// see SCENARIOS OB-47: neither a served nor a refused scrape writes the metrics token to the log.
func TestOB47MetricsTokenIsNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	e := newMetricsEnv(t, metricsToken, func(c *Config) {
		c.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		c.Metrics = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c.Logger.InfoContext(r.Context(), "scraped")
			_, _ = w.Write([]byte(metricsBody))
		})
	})
	served := e.do(t, http.MethodGet, metricsPath, metricsToken, nil)
	refused := e.do(t, http.MethodGet, "/api/v1/snapshot", metricsToken, nil)
	if served.StatusCode != http.StatusOK || refused.StatusCode != http.StatusUnauthorized {
		t.Fatalf("statuses = %d and %d, want 200 and 401", served.StatusCode, refused.StatusCode)
	}
	e.srv.Close()
	if !strings.Contains(logs.String(), "scraped") {
		t.Fatalf("log = %q, want the line of the scrape", logs.String())
	}
	if strings.Contains(logs.String()+string(refused.Body), metricsToken) {
		t.Errorf("the log or the refusal holds the metrics token: %s %s", logs.String(), refused.Body)
	}
}

// see SCENARIOS OB-49: New refuses a metrics token one character too short and takes one of exactly the minimum.
func TestOB49NewRefusesAShortMetricsToken(t *testing.T) {
	build := func(token string) error {
		reg := NewRegistry()
		RegisterBuiltins(reg)
		_, err := New(Config{OwnerToken: ownerToken, Registry: reg,
			MetricsToken: config.MetricsToken{Env: metricsEnvName, Value: token}})
		return err
	}
	minimum := strings.Repeat("k", config.MinMetricsTokenLen)
	if err := build(minimum); err != nil {
		t.Errorf("New with the minimum length = %v, want nil", err)
	}
	short := minimum[1:]
	err := build(short)
	if !errors.Is(err, config.ErrMetricsTokenShort) {
		t.Fatalf("New one below the minimum = %v, want ErrMetricsTokenShort", err)
	}
	if !strings.Contains(err.Error(), metricsEnvName) || !strings.Contains(err.Error(), strconv.Itoa(config.MinMetricsTokenLen)) ||
		strings.Contains(err.Error(), short) {
		t.Errorf("New = %q, want the variable and the minimum, not the token", err)
	}
}
