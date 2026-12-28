package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
)

const (
	metricsTokenEnv = "FANIN_METRICS_TOKEN"
	metricsToken    = "metrics-token-0123456789-abcdefghijk"
)

// metricsConfig is writeConfig with GET /metrics on and a metrics token variable.
func metricsConfig(t *testing.T, more ...string) string {
	t.Helper()
	dir := writeConfig(t, t.TempDir(), "127.0.0.1:0")
	f, err := os.OpenFile(filepath.Join(dir, "fanin.yaml"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("metrics_token_env: " + metricsTokenEnv + "\nmetrics:\n  prometheus:\n    enabled: true\n" + strings.Join(more, ""))
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	return dir
}

// see SCENARIOS OB-47: fanind reads the token from the named variable and serves the scrape, not the snapshot.
func TestOB47DaemonServesAScrapeWithTheMetricsToken(t *testing.T) {
	d := startEnv(t, metricsConfig(t), map[string]string{tokenEnv: token, metricsTokenEnv: metricsToken})
	get := func(path string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, d.url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+metricsToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}
	if code, body := get("/metrics"); code != http.StatusOK || !strings.Contains(body, "fanin_build_info") {
		t.Errorf("GET /metrics = %d %s, want 200 with the metrics", code, body)
	}
	if code, _ := get("/api/v1/snapshot"); code != http.StatusUnauthorized {
		t.Errorf("GET /api/v1/snapshot = %d, want 401", code)
	}
	d.cancel()
	if err := <-d.done; err != nil {
		t.Errorf("run after cancel: %v, want nil", err)
	}
	if strings.Contains(d.logs.String(), metricsToken) {
		t.Error("the log carries the metrics token")
	}
}

// see SCENARIOS OB-47, OB-49: two variables with one value stop the start.
func TestOB47DaemonRefusesASharedMetricsToken(t *testing.T) {
	const proxyEnv = "PROXY_SECRET"
	proxy := "trusted_proxy:\n  cidrs: [192.0.2.10/32]\n  user_header: X-User\n  secret_header: X-Proxy-Secret\n" +
		"  secret_env: " + proxyEnv + "\n"
	for name, tc := range map[string]struct {
		yaml string
		env  map[string]string
	}{
		"owner":        {"", map[string]string{tokenEnv: metricsToken, metricsTokenEnv: metricsToken}},
		"proxy_secret": {proxy, map[string]string{tokenEnv: token, metricsTokenEnv: metricsToken, proxyEnv: metricsToken}},
	} {
		t.Run("OB-49_"+name, func(t *testing.T) {
			err := run(context.Background(), []string{flagConfig, metricsConfig(t, tc.yaml)}, deps{
				getenv: func(k string) string { return tc.env[k] }, logOut: &bytes.Buffer{}, clock: clock.NewManual(t0),
				probe: freeLocks{}, ready: func(string) { t.Error("ready called for a refused start") }})
			if !errors.Is(err, config.ErrMetricsTokenShared) {
				t.Errorf("run = %v, want ErrMetricsTokenShared", err)
			}
		})
	}
}
