package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/cli"
)

const statsCausesPath = "/api/v1/stats/causes"

const statsCausesBody = `{"range":"7d","project":"","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z",
"answers_from":"2026-11-20T09:30:00Z","gated":50,"previous_gated":40,"rows":[
{"key":"red:lint","tasks":20,"rate":40,"previous_tasks":10,"previous_rate":25,"status":"regressed"},
{"key":"red:test","tasks":5,"rate":10,"previous_tasks":12,"previous_rate":30,"status":"improved"},
{"key":"owner:hold_lift","tasks":1,"rate":2,"previous_tasks":0,"previous_rate":null,"status":"too_little_data"}]}`

const statsCausesWant = `recurring costs 2026-11-25 12:00 to 2026-12-02 12:00 UTC (7d), all projects
gated tasks 50, before 40; answers counted since 2026-11-20 09:30
Key              Tasks  Per 100  Before  Per 100  Status
red:lint         20     40.0     10      25.0     regressed
red:test         5      10.0     12      30.0     improved
owner:hold_lift  1      2.0      0       -        too_little_data
`

func causesServer(t *testing.T, status int, body string, query *string) map[string]string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != statsCausesPath {
			http.NotFound(w, r)
			return
		}
		if query != nil {
			*query = r.URL.RawQuery
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return map[string]string{envURL: srv.URL, envToken: statusToken}
}

// TestStatsCausesSF92: see SCENARIOS SF-92. fanin stats causes prints one line per key with both rates and a status.
func TestStatsCausesSF92(t *testing.T) {
	run := func(env map[string]string, args ...string) (int, string, string) {
		return runArgs(t, defaultRegistry, env, append([]string{cmdStats, "causes"}, args...)...)
	}
	t.Run("SF-92_prints_the_table", func(t *testing.T) {
		var query string
		code, out, errOut := run(causesServer(t, http.StatusOK, statsCausesBody, &query), "--range", "7d",
			"--project", projAlpha)
		if code != cli.ExitOK {
			t.Fatalf("exit %d err %q", code, errOut)
		}
		if d := cmp.Diff(statsCausesWant, out); d != "" {
			t.Errorf("output (-want +got):\n%s", d)
		}
		if query != "range=7d&project="+projAlpha {
			t.Errorf("query = %q", query)
		}
	})
	t.Run("SF-92_no_cost_and_no_answer_yet", func(t *testing.T) {
		code, out, _ := run(causesServer(t, http.StatusOK,
			`{"range":"7d","project":"alpha","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z","gated":0,"previous_gated":0,"rows":[]}`, nil))
		for _, want := range []string{"project alpha", "no answer counted yet", "no recurring cost in the window"} {
			if code != cli.ExitOK || !strings.Contains(out, want) {
				t.Errorf("exit %d out %q lacks %q", code, out, want)
			}
		}
	})
	t.Run("SF-92_a_store_error_is_exit_1", func(t *testing.T) {
		code, _, errOut := run(causesServer(t, http.StatusInternalServerError,
			`{"error":{"code":"internal","message":"disk gone"}}`, nil))
		if code != cli.ExitError || !strings.Contains(errOut, "disk gone") {
			t.Errorf("exit %d err %q, want 1 and the cause", code, errOut)
		}
	})
	t.Run("SF-92_bad_arguments_are_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{"now"}, {"--since", "2d"}} {
			if code, _, _ := run(causesServer(t, http.StatusOK, statsCausesBody, nil), args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want a usage error", args, code)
			}
		}
	})
}
