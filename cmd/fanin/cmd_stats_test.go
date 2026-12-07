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
			if code != cli.ExitUsage || !strings.Contains(errOut, "rebuild") || !strings.Contains(errOut, "breakdown") {
				t.Errorf("args %v: exit %d err %q, want a usage error naming rebuild", args, code, errOut)
			}
		}
	})
}

// TestStatsBreakdownOA52 covers SCENARIOS OA-52: fanin stats breakdown prints the owner interventions per group.
func TestStatsBreakdownOA52(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/stats/breakdown" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"metric":"owner_interventions","unit":"count","by":"kind","range":"7d","project":"alpha",
			"groups":[{"key":"hold_add","value":1,"samples":1},{"key":"task_resume","value":3,"samples":3}]}`)
	}))
	t.Cleanup(srv.Close)
	run := func(args ...string) (int, string, string) {
		return runArgs(t, defaultRegistry, map[string]string{envURL: srv.URL, envToken: statusToken},
			append([]string{cmdStats}, args...)...)
	}
	t.Run("OA-52_prints_a_line_per_group", func(t *testing.T) {
		code, out, errOut := run("breakdown", "--metric", "owner_interventions", "--by", "kind", "--range", "7d", "--project", "alpha")
		if code != cli.ExitOK || !strings.Contains(out, "hold_add") || !strings.Contains(out, "task_resume") || !strings.Contains(out, "3") {
			t.Fatalf("exit %d out %q err %q", code, out, errOut)
		}
		for _, want := range []string{"metric=owner_interventions", "by=kind", "range=7d", "project=alpha"} {
			if !strings.Contains(query, want) {
				t.Errorf("query %q lacks %s", query, want)
			}
		}
	})
	t.Run("OA-52_defaults_to_interventions_by_project", func(t *testing.T) {
		if code, _, errOut := run("breakdown"); code != cli.ExitOK {
			t.Fatalf("exit %d err %q", code, errOut)
		}
		for _, want := range []string{"metric=owner_interventions", "by=project"} {
			if !strings.Contains(query, want) {
				t.Errorf("query %q lacks %s", query, want)
			}
		}
	})
	t.Run("OA-52_an_extra_argument_is_a_usage_error", func(t *testing.T) {
		if code, _, errOut := run("breakdown", "now"); code != cli.ExitUsage || !strings.Contains(errOut, "breakdown") {
			t.Fatalf("exit %d err %q, want a usage error", code, errOut)
		}
	})
}
