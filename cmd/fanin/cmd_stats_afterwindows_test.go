package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
)

const afterWindowsPath = "/api/v1/stats/after-windows"

// TestStatsAfterWindowsSF42 covers SCENARIOS SF-42: fanin stats after-windows prints the sums and the edges.
func TestStatsAfterWindowsSF42(t *testing.T) {
	var query string
	body := `{"since":"2026-11-23T00:00:00Z","to":"2026-12-07T00:00:00Z","project":"alpha",
		"edges":[{"project":"alpha","child":"b","parent":"a","status":"merged","green_at":"2026-12-06T10:00:00Z",
		"merged_at":"2026-12-06T10:30:00Z","window_seconds":1800,"covered_seconds":600,"head_changed":true,
		"other_ready":true,"lane_free":false}],
		"projects":[{"project":"alpha","edges":1,"windows":1,"gross_seconds":1800,"uncovered_seconds":1200,
		"unchanged_gross_seconds":0,"unchanged_uncovered_seconds":0}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != afterWindowsPath {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	run := func(args ...string) (int, string, string) {
		return runArgs(t, defaultRegistry, map[string]string{envURL: srv.URL, envToken: statusToken},
			append([]string{cmdStats, "after-windows"}, args...)...)
	}
	t.Run("SF-42_prints_the_sums_and_a_line_per_edge", func(t *testing.T) {
		code, out, errOut := run("--project", projAlpha, "--since", "14d")
		if code != cli.ExitOK {
			t.Fatalf("exit %d out %q err %q", code, out, errOut)
		}
		for _, want := range []string{projAlpha, "gross 30m0s", "uncovered 20m0s", "b after a", "head changed", "other ready"} {
			if !strings.Contains(out, want) {
				t.Errorf("out %q lacks %q", out, want)
			}
		}
		for _, want := range []string{"project=alpha", "since=14d"} {
			if !strings.Contains(query, want) {
				t.Errorf("query %q lacks %s", query, want)
			}
		}
	})
	t.Run("SF-42_no_flags_send_no_filter", func(t *testing.T) {
		if code, _, errOut := run(); code != cli.ExitOK || query != "" {
			t.Fatalf("exit %d err %q query %q, want 0 and no query", code, errOut, query)
		}
	})
	t.Run("SF-42_an_extra_argument_is_a_usage_error", func(t *testing.T) {
		if code, _, errOut := run("now"); code != cli.ExitUsage || !strings.Contains(errOut, "after-windows") {
			t.Fatalf("exit %d err %q, want a usage error", code, errOut)
		}
	})
	t.Run("SF-42_a_daemon_error_is_exit_1_with_the_cause", func(t *testing.T) {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"code":"internal","message":"event 7 unreadable"}}`)
		}))
		t.Cleanup(bad.Close)
		code, _, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: bad.URL, envToken: statusToken},
			cmdStats, "after-windows")
		if code != cli.ExitError || !strings.Contains(errOut, "event 7 unreadable") {
			t.Fatalf("exit %d err %q, want 1 and the cause", code, errOut)
		}
	})
}
