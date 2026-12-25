package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
)

const learnPath = "/api/v1/stats/learn"

// TestStatsLearnLR9 covers SCENARIOS LR-9: fanin stats learn prints each learn task with its before and after count.
func TestStatsLearnLR9(t *testing.T) {
	var query string
	body := `{"project":"alpha","tasks":[
		{"task":"alpha-9","project":"alpha","cause":"lint","state":"done","pr":12,"before":6,"threshold":5,
		"window_seconds":604800,"after":1,"dropped":0,"created_at":"2026-12-06T10:00:00Z","merge_commit":"abc",
		"merged_at":"2026-12-07T10:00:00Z","kind":"fix","verdict":"ineffective"},
		{"task":"alpha-3","project":"alpha","cause":"test","state":"queued","pr":0,"before":5,"threshold":5,
		"window_seconds":3600,"after":null,"dropped":1,"created_at":"2026-12-06T09:00:00Z"}]}`
	serve := func(answer string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != learnPath {
				http.NotFound(w, r)
				return
			}
			query = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, answer)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	run := func(srv *httptest.Server, args ...string) (int, string, string) {
		return runArgs(t, defaultRegistry, map[string]string{envURL: srv.URL, envToken: statusToken},
			append([]string{cmdStats, "learn"}, args...)...)
	}
	t.Run("LR-9_prints_a_line_per_learn_task", func(t *testing.T) {
		code, out, errOut := run(serve(body), "--project", projAlpha)
		if code != cli.ExitOK {
			t.Fatalf("exit %d out %q err %q", code, out, errOut)
		}
		for _, want := range []string{"alpha alpha-9: cause lint, done, PR #12; before 6 in 7d (threshold 5), after 1 since the merge (abc), verdict ineffective",
			"alpha alpha-3: cause test, queued, no PR; before 5 in 1h0m0s (threshold 5), not merged"} {
			if !strings.Contains(out, want) {
				t.Errorf("out %q lacks %q", out, want)
			}
		}
		if query != "project="+projAlpha {
			t.Errorf("query = %q, want project=%s", query, projAlpha)
		}
	})
	t.Run("QL-42_a_check_row_names_its_kind", func(t *testing.T) {
		row := `{"tasks":[{"task":"alpha-4","project":"alpha","cause":"review:gofmt","kind":"check","state":"queued",
			"pr":0,"before":2,"threshold":2,"window_seconds":604800,"after":null,"created_at":"2026-12-06T09:00:00Z"}]}`
		_, out, _ := run(serve(row))
		if want := "alpha alpha-4: cause review:gofmt, kind check, queued"; !strings.Contains(out, want) {
			t.Errorf("out %q lacks %q", out, want)
		}
	})
	t.Run("LR-9_none_says_so", func(t *testing.T) {
		code, out, _ := run(serve(`{"tasks":[]}`))
		if code != cli.ExitOK || !strings.Contains(out, "no learn task yet") || query != "" {
			t.Errorf("exit %d out %q query %q", code, out, query)
		}
	})
	t.Run("LR-9_an_extra_argument_is_a_usage_error", func(t *testing.T) {
		if code, _, errOut := run(serve(body), "now"); code != cli.ExitUsage || !strings.Contains(errOut, "stats learn") {
			t.Fatalf("exit %d err %q, want a usage error", code, errOut)
		}
	})
	t.Run("LR-9_a_bad_flag_is_a_usage_error", func(t *testing.T) {
		if code, _, _ := run(serve(body), "--since", "2d"); code != cli.ExitUsage {
			t.Fatalf("exit %d, want a usage error", code)
		}
	})
	t.Run("LR-9_a_daemon_error_is_exit_1_with_the_cause", func(t *testing.T) {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"code":"internal","message":"learn rows unreadable"}}`)
		}))
		t.Cleanup(bad.Close)
		if code, _, errOut := run(bad); code != cli.ExitError || !strings.Contains(errOut, "learn rows unreadable") {
			t.Fatalf("exit %d err %q, want 1 and the cause", code, errOut)
		}
	})
}
