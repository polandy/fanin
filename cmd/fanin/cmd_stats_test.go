package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
)

const cmdStats = "stats"

// TestStatsRebuild covers SCENARIOS SF-7: fanin stats rebuild asks the running fanind and prints its answer.
func TestStatsRebuild(t *testing.T) {
	serve := func(t *testing.T, status int, body string) string {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/v1/stats/rebuild" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	run := func(url string, args ...string) (int, string, string) {
		return runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken},
			append([]string{cmdStats}, args...)...)
	}
	t.Run("SF-7_prints_the_detail", func(t *testing.T) {
		code, out, errOut := run(serve(t, http.StatusOK, `{"status":"ok","detail":"rebuilt 3 tasks, 4 runs"}`), "rebuild")
		if code != cli.ExitOK || !strings.Contains(out, "rebuilt 3 tasks, 4 runs") {
			t.Fatalf("exit %d out %q err %q", code, out, errOut)
		}
	})
	t.Run("SF-7_a_failure_is_exit_1_with_the_cause", func(t *testing.T) {
		code, _, errOut := run(serve(t, http.StatusInternalServerError,
			`{"error":{"code":"internal","message":"store closed"}}`), "rebuild")
		if code != cli.ExitError || !strings.Contains(errOut, "store closed") {
			t.Fatalf("exit %d err %q, want 1 and the cause", code, errOut)
		}
	})
	t.Run("SF-7_needs_the_rebuild_subcommand", func(t *testing.T) {
		for _, args := range [][]string{nil, {verbBogus}, {"rebuild", "now"}} {
			code, _, errOut := run(serve(t, http.StatusOK, `{}`), args...)
			if code != cli.ExitUsage || !strings.Contains(errOut, "rebuild") {
				t.Errorf("args %v: exit %d err %q, want a usage error naming rebuild", args, code, errOut)
			}
		}
	})
}
