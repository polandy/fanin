package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/cli"
)

const settingsBody = `{"global":{"policy":"autopilot","limits":{"answers_per_task":4,"resumes_per_task":2,` +
	`"new_tasks_per_run":10,"merges_per_run":30}},"projects":[{"project":"alpha","own":true,"policy":"ask",` +
	`"limits":{"answers_per_task":4,"resumes_per_task":2,"new_tasks_per_run":10,"merges_per_run":5}}]}`

const (
	cmdAutonomy = "autonomy"
	getSettings = "GET /api/v1/settings"
)

// autonomyDaemon records each request as "METHOD path body".
func autonomyDaemon(t *testing.T) (func() []string, string) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(settingsBody))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","detail":"saved"}`))
	}))
	t.Cleanup(srv.Close)
	return func() []string { mu.Lock(); defer mu.Unlock(); return got }, srv.URL
}

func TestAutonomyCommandAU23(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode int
		want     []string
		sent     []string
	}{
		{name: "show_lists_global_and_projects", args: []string{cmdAutonomy}, wantCode: cli.ExitOK,
			want: []string{"global", "policy=autopilot", projAlpha, "policy=ask", "merges_per_run=5", "own"},
			sent: []string{getSettings}},
		{name: "show_of_one_project", args: []string{cmdAutonomy, autonomyShow, projectFlag, projAlpha}, wantCode: cli.ExitOK,
			want: []string{projAlpha, "policy=ask"}, sent: []string{getSettings}},
		{name: "show_of_an_unknown_project", args: []string{cmdAutonomy, autonomyShow, projectFlag, verbBogus},
			wantCode: cli.ExitError, want: []string{verbBogus}, sent: []string{getSettings}},
		{name: "set_global", args: []string{cmdAutonomy, autonomySet, "--policy", "ask"}, wantCode: cli.ExitOK,
			want: []string{"global: saved"}, sent: []string{`PUT /api/v1/settings/autonomy {"policy":"ask"}`}},
		{name: "set_of_a_project_sends_only_what_is_named",
			args:     []string{cmdAutonomy, autonomySet, projectFlag, projAlpha, "--merges-per-run", "5", "--answers-per-task", "2"},
			wantCode: cli.ExitOK, want: []string{"alpha: saved"},
			sent: []string{`PUT /api/v1/projects/alpha/autonomy {"limits":{"answers_per_task":2,"merges_per_run":5}}`}},
		{name: "set_sends_a_zero_for_the_daemon_to_refuse", args: []string{cmdAutonomy, autonomySet, "--resumes-per-task", "0"},
			wantCode: cli.ExitOK, sent: []string{`PUT /api/v1/settings/autonomy {"limits":{"resumes_per_task":0}}`}},
		{name: "set_of_nothing_is_a_usage_error", args: []string{cmdAutonomy, autonomySet}, wantCode: cli.ExitUsage},
		{name: "clear_a_project", args: []string{cmdAutonomy, autonomyClear, projectFlag, projAlpha}, wantCode: cli.ExitOK,
			want: []string{"alpha: saved"}, sent: []string{"DELETE /api/v1/projects/alpha/autonomy"}},
		{name: "clear_needs_a_project", args: []string{cmdAutonomy, autonomyClear}, wantCode: cli.ExitUsage,
			want: []string{projectFlag}},
		{name: "an_unknown_verb_is_a_usage_error", args: []string{cmdAutonomy, "reset"}, wantCode: cli.ExitUsage},
	}
	for _, tc := range tests {
		t.Run("AU-23_"+tc.name, func(t *testing.T) {
			sent, url := autonomyDaemon(t)
			code, o, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: fakeOwner}, tc.args...)
			out := o + errOut
			if code != tc.wantCode {
				t.Errorf("exit = %d, want %d: %s", code, tc.wantCode, out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output %q misses %q", out, w)
				}
			}
			if d := cmp.Diff(tc.sent, sent()); d != "" {
				t.Errorf("requests (-want +got):\n%s", d)
			}
		})
	}
}
