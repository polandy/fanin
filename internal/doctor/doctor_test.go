package doctor_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"github.com/polandy/fanin/internal/archive"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"

	"github.com/google/go-cmp/cmp"
)

const (
	ghToken    = "ghp_0123456789abcdefghijklmnopqrstuv"
	giteaToken = "gitea-secret-token-value"
	projAlpha  = "alpha"
	projBeta   = "beta"
	cmdGhAuth  = "gh auth status"
)

var errNotFound = errors.New("executable file not found in $PATH")

// fakeRunner answers by program and its first words; everything it was not told about is an error.
type fakeRunner struct {
	answers map[string]string
	fails   map[string]error
	seen    []runtime.Cmd
}

func (f *fakeRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	f.seen = append(f.seen, cmd)
	key := strings.Join(cmd.Argv, " ")
	if len(cmd.Argv) > 0 && cmd.Argv[0] == "curl" {
		key = "curl " + string(cmd.Stdin)
	}
	for prefix, err := range f.fails {
		if strings.HasPrefix(key, prefix) {
			return runtime.Result{}, err
		}
	}
	for prefix, out := range f.answers {
		if strings.HasPrefix(key, prefix) {
			return runtime.Result{Stdout: []byte(out)}, nil
		}
	}
	return runtime.Result{}, errNotFound
}

func healthy() *fakeRunner {
	return &fakeRunner{answers: map[string]string{
		"herdr workspace list":    "[]",
		cmdPgrepHerdr:             "7\n",
		"systemctl is-active":     "active\n",
		"systemctl show fanind":   "Environment=PATH=/unit/bin\n",
		cmdUnitTmp:                "LoadState=loaded\nPrivateTmp=no\n",
		"git -C /r/alpha remote":  "git@github.com:acme/alpha.git\n",
		"git -C /r/beta remote":   "https://git.example.com/acme/beta.git\n",
		cmdGhAuth:                 "Logged in\n",
		"gh api repos/acme/alpha": `["ci","fanin/review"]`,
		"curl url = \"https://git.example.com/api/v1/user\"":                                    `{"login":"bot"}`,
		"curl url = \"https://git.example.com/api/v1/repos/acme/beta/branch_protections/main\"": `{"status_check_contexts":["ci","fanin/review"]}`,
	}}
}

func writeConfig(t *testing.T, mutate func(files map[string]string)) string {
	t.Helper()
	files := map[string]string{
		"fanin.yaml": "listen: 127.0.0.1:7420\nstore: fanin.db\nowner_token_env: FANIN_OWNER_TOKEN\nowner_confirm_token_env: FANIN_CONFIRM_TOKEN\n",
		"forges.yaml": "forges:\n  github:\n    kind: github\n    token_env: GH_TOKEN\n" +
			"  gitea:\n    kind: gitea\n    url: https://git.example.com\n    token_env: GITEA_TOKEN\n",
		"worker-kinds.yaml":   "kinds:\n  claude:\n    runtime: herdr\n",
		"projects/alpha.yaml": "path: /r/alpha\nhost: local\nforge: github\nbase: main\nmax_parallel: 1\n",
		"projects/beta.yaml":  "path: /r/beta\nhost: local\nforge: gitea\nbase: main\nmax_parallel: 1\n",
	}
	if mutate != nil {
		mutate(files)
	}
	dir := t.TempDir()
	for rel, body := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	storetest.CopyTo(t, filepath.Join(dir, "fanin.db"))
	return dir
}

func env(name string) string {
	switch name {
	case "GH_TOKEN":
		return ghToken
	case "GITEA_TOKEN":
		return giteaToken
	case "FANIN_CONFIRM_TOKEN":
		return "confirm-value"
	}
	return ""
}

func run(t *testing.T, dir string, r runtime.Runner, getenv func(string) string) []doctor.Result {
	t.Helper()
	return doctor.Run(context.Background(), doctor.Deps{ConfigDir: dir, Runner: r, Getenv: getenv, Cgroups: fakeCgroups{7: cgroupUser},
		FindInPath: func(name, _ string) (string, error) { return "/unit/bin/" + name, nil }})
}

func runCgroups(t *testing.T, dir string, r runtime.Runner, c doctor.CgroupReader) []doctor.Result {
	t.Helper()
	return doctor.Run(context.Background(), doctor.Deps{ConfigDir: dir, Runner: r, Getenv: env, Cgroups: c,
		FindInPath: func(name, _ string) (string, error) { return "/unit/bin/" + name, nil }})
}

func find(t *testing.T, res []doctor.Result, check, subject string) doctor.Result {
	t.Helper()
	for _, r := range res {
		if r.Check == check && r.Subject == subject {
			return r
		}
	}
	t.Fatalf("no result for %s %q in %v", check, subject, res)
	return doctor.Result{}
}

func TestDoctor(t *testing.T) {
	t.Run("OB-3_a_healthy_setup_is_ok_in_every_row", func(t *testing.T) {
		res := run(t, writeConfig(t, nil), healthy(), env)
		for _, r := range res {
			if (r.Check == doctor.CheckNotify || r.Check == doctor.CheckQueueToken || r.Check == doctor.CheckMetricsToken || r.Check == doctor.CheckHostToolchain) && r.Status == doctor.Skip {
				continue
			}
			if r.Status != doctor.OK {
				t.Errorf("%s %s = %s (%s), want ok", r.Check, r.Subject, r.Status, r.Detail)
			}
		}
		for _, c := range []struct{ check, subject string }{
			{doctor.CheckConfig, ""}, {doctor.CheckStore, ""}, {doctor.CheckHerdr, ""}, {doctor.CheckSystemd, doctor.Unit},
			{doctor.CheckForgeAuth, projAlpha}, {doctor.CheckForgeAuth, projBeta},
			{doctor.CheckProtection, projAlpha}, {doctor.CheckProtection, projBeta},
		} {
			find(t, res, c.check, c.subject)
		}
		if doctor.Failed(res) != 0 {
			t.Errorf("Failed = %d, want 0", doctor.Failed(res))
		}
	})

	t.Run("OB-3_a_missing_component_is_an_error_never_ok", func(t *testing.T) {
		for _, tc := range []struct {
			name, check, subject string
			drop                 string
		}{
			{"herdr", doctor.CheckHerdr, "", "herdr workspace list"},
			{"systemd", doctor.CheckSystemd, doctor.Unit, "systemctl is-active"},
			{"github_auth", doctor.CheckForgeAuth, projAlpha, cmdGhAuth},
			{"gitea_auth", doctor.CheckForgeAuth, projBeta, "curl url = \"https://git.example.com/api/v1/user\""},
			{"github_protection", doctor.CheckProtection, projAlpha, "gh api repos/acme/alpha"},
			{"repo_unknown", doctor.CheckProtection, projBeta, "git -C /r/beta remote"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r := healthy()
				delete(r.answers, tc.drop)
				res := run(t, writeConfig(t, nil), r, env)
				got := find(t, res, tc.check, tc.subject)
				if got.Status != doctor.Fail || got.Detail == "" {
					t.Errorf("%s = %s %q, want fail with a cause", tc.name, got.Status, got.Detail)
				}
				if doctor.Failed(res) == 0 {
					t.Error("Failed = 0, want the missing component counted")
				}
			})
		}
	})

	t.Run("OB-3_unknown_systemd_state_is_an_error", func(t *testing.T) {
		r := healthy()
		r.answers["systemctl is-active"] = "inactive\n"
		got := find(t, run(t, writeConfig(t, nil), r, env), doctor.CheckSystemd, doctor.Unit)
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "inactive") {
			t.Errorf("systemd = %s %q, want fail naming the state", got.Status, got.Detail)
		}
	})

	t.Run("OB-3_branch_protection_without_the_review_status_is_an_error", func(t *testing.T) {
		r := healthy()
		r.answers["gh api repos/acme/alpha"] = `["ci"]`
		got := find(t, run(t, writeConfig(t, nil), r, env), doctor.CheckProtection, projAlpha)
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "fanin/review") {
			t.Errorf("protection = %s %q, want fail naming fanin/review", got.Status, got.Detail)
		}
	})

	t.Run("OB-3_unreadable_protection_answer_is_an_error_not_a_verdict", func(t *testing.T) {
		r := healthy()
		r.answers["gh api repos/acme/alpha"] = "not json"
		got := find(t, run(t, writeConfig(t, nil), r, env), doctor.CheckProtection, projAlpha)
		if got.Status != doctor.Fail {
			t.Errorf("protection = %s, want fail", got.Status)
		}
	})

	t.Run("OB-3_empty_forge_token_is_an_error", func(t *testing.T) {
		noToken := func(name string) string {
			if name == "GITEA_TOKEN" {
				return ""
			}
			return env(name)
		}
		got := find(t, run(t, writeConfig(t, nil), healthy(), noToken), doctor.CheckForgeAuth, projBeta)
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "GITEA_TOKEN") {
			t.Errorf("forge auth = %s %q, want fail naming GITEA_TOKEN", got.Status, got.Detail)
		}
	})

	t.Run("OB-3_invalid_config_fails_and_no_other_row_is_ok", func(t *testing.T) {
		dir := writeConfig(t, func(f map[string]string) { f["projects/alpha.yaml"] = "path: /r/alpha\nbogus: 1\n" })
		res := run(t, dir, healthy(), env)
		if got := find(t, res, doctor.CheckConfig, ""); got.Status != doctor.Fail {
			t.Fatalf("config = %s, want fail", got.Status)
		}
		for _, r := range res {
			if r.Status == doctor.OK {
				t.Errorf("%s %s is ok after an invalid config", r.Check, r.Subject)
			}
		}
	})

	t.Run("OB-3_missing_store_file_is_an_error", func(t *testing.T) {
		dir := writeConfig(t, nil)
		if err := os.Remove(filepath.Join(dir, "fanin.db")); err != nil {
			t.Fatal(err)
		}
		got := find(t, run(t, dir, healthy(), env), doctor.CheckStore, "")
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "fanin.db") {
			t.Errorf("store = %s %q, want fail naming the file", got.Status, got.Detail)
		}
	})

	t.Run("OB-3_remote_host_project_is_skipped_with_a_reason_not_ok", func(t *testing.T) {
		dir := writeConfig(t, func(f map[string]string) {
			f["hosts.yaml"] = "hosts:\n  far:\n    address: far.example.com\n"
			f["projects/alpha.yaml"] = "path: /r/alpha\nhost: far\nforge: github\nbase: main\nmax_parallel: 1\n"
		})
		got := find(t, run(t, dir, healthy(), env), doctor.CheckProtection, projAlpha)
		if got.Status != doctor.Skip || !strings.Contains(got.Detail, "far") {
			t.Errorf("protection = %s %q, want skip naming the host", got.Status, got.Detail)
		}
	})

	t.Run("GT-10_tokens_never_appear_in_any_result_or_command_line", func(t *testing.T) {
		r := healthy()
		// A tool that echoes the token in its error must not leak it through the table.
		r.fails = map[string]error{cmdGhAuth: errors.New("auth failed for " + ghToken + " Authorization: token " + giteaToken)}
		res := run(t, writeConfig(t, nil), r, env)
		for _, x := range res {
			for _, secret := range []string{ghToken, giteaToken} {
				if strings.Contains(x.Detail, secret) || strings.Contains(x.Subject, secret) {
					t.Errorf("%s %s leaks a token: %q", x.Check, x.Subject, x.Detail)
				}
			}
		}
		for _, c := range r.seen {
			for _, a := range c.Argv {
				if strings.Contains(a, giteaToken) {
					t.Errorf("token in argv %v; pass it on stdin", c.Argv)
				}
			}
		}
	})
}

const ciWorkflow = ".github/workflows/ci.yml"

// see SCENARIOS GH-22
func TestJobTimeouts(t *testing.T) {
	const bounded = "jobs:\n  test:\n    timeout-minutes: 15\n    runs-on: x\n  call:\n    uses: ./.github/workflows/r.yml\n"
	const unbounded = "jobs:\n  lint:\n    runs-on: x\n  test:\n    timeout-minutes: 15\n    runs-on: x\n  e2e:\n    runs-on: x\n"
	rows := func(t *testing.T, files map[string]string) []doctor.Result {
		t.Helper()
		repo := t.TempDir()
		for rel, body := range files {
			path := filepath.Join(repo, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		dir := writeConfig(t, func(f map[string]string) {
			f["projects/alpha.yaml"] = "path: " + repo + "\nhost: local\nforge: github\nbase: main\nmax_parallel: 1\n"
		})
		return run(t, dir, healthy(), env)
	}
	t.Run("GH-22_github_jobs_without_a_timeout_warn_and_name_each_job", func(t *testing.T) {
		got := find(t, rows(t, map[string]string{ciWorkflow: unbounded}), doctor.CheckJobTimeouts, projAlpha)
		want := ".github/workflows/ci.yml:e2e, .github/workflows/ci.yml:lint"
		if got.Status != doctor.Warn || !strings.Contains(got.Detail, want) {
			t.Errorf("job-timeouts = %s %q, want warn naming %q", got.Status, got.Detail, want)
		}
	})
	t.Run("GH-22_gitea_workflows_are_read_too", func(t *testing.T) {
		got := find(t, rows(t, map[string]string{".gitea/workflows/ci.yaml": unbounded}), doctor.CheckJobTimeouts, projAlpha)
		if got.Status != doctor.Warn || !strings.Contains(got.Detail, ".gitea/workflows/ci.yaml:lint") {
			t.Errorf("job-timeouts = %s %q, want warn naming the gitea job", got.Status, got.Detail)
		}
	})
	t.Run("GH-22_a_warning_does_not_fail_the_run", func(t *testing.T) {
		res := rows(t, map[string]string{ciWorkflow: unbounded})
		for _, r := range res {
			if r.Check == doctor.CheckJobTimeouts && r.Status == doctor.Fail {
				t.Errorf("job-timeouts = %s, want warn", r.Status)
			}
		}
	})
	t.Run("GH-22_bounded_jobs_and_reusable_calls_are_ok", func(t *testing.T) {
		got := find(t, rows(t, map[string]string{ciWorkflow: bounded}), doctor.CheckJobTimeouts, projAlpha)
		if got.Status != doctor.OK {
			t.Errorf("job-timeouts = %s %q, want ok", got.Status, got.Detail)
		}
	})
	t.Run("GH-22_an_unreadable_workflow_is_an_error_not_a_pass", func(t *testing.T) {
		got := find(t, rows(t, map[string]string{ciWorkflow: "jobs: [\n"}), doctor.CheckJobTimeouts, projAlpha)
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "ci.yml") {
			t.Errorf("job-timeouts = %s %q, want fail naming the file", got.Status, got.Detail)
		}
	})
	t.Run("GH-22_no_workflow_files_give_no_row", func(t *testing.T) {
		for _, r := range rows(t, nil) {
			if r.Check == doctor.CheckJobTimeouts && r.Subject == projAlpha {
				t.Errorf("got row %+v, want none without workflow files", r)
			}
		}
	})
}

// TestNotify see SCENARIOS OA-39: an unconfigured notifier is reported as off, never failed; a configured one
// fails only when its token variable is empty.
func TestNotify(t *testing.T) {
	ntfyYAML := "notify:\n  kind: ntfy\n  ntfy_url: https://ntfy.example\n  ntfy_topic: fanin\n  ntfy_token_env: NTFY_TOKEN\n  ui_url: https://fanin.example/ui\n"
	withNtfy := func(files map[string]string) { files["fanin.yaml"] += ntfyYAML }
	t.Run("OA-39_unconfigured_is_off_not_failed", func(t *testing.T) {
		res := run(t, writeConfig(t, nil), healthy(), env)
		got := find(t, res, doctor.CheckNotify, "")
		if got.Status != doctor.Skip || !strings.Contains(got.Detail, "off") {
			t.Errorf("notify = %s %q, want skip naming off", got.Status, got.Detail)
		}
	})
	t.Run("OA-39_configured_with_a_token_is_ok", func(t *testing.T) {
		withToken := func(name string) string {
			if name == "NTFY_TOKEN" {
				return "tk_doctor-secret"
			}
			return env(name)
		}
		res := run(t, writeConfig(t, withNtfy), healthy(), withToken)
		got := find(t, res, doctor.CheckNotify, "")
		if got.Status != doctor.OK || strings.Contains(got.Detail, "tk_doctor-secret") {
			t.Errorf("notify = %s %q, want ok without the token", got.Status, got.Detail)
		}
	})
	t.Run("OA-39_empty_token_variable_fails", func(t *testing.T) {
		res := run(t, writeConfig(t, withNtfy), healthy(), env)
		if got := find(t, res, doctor.CheckNotify, ""); got.Status != doctor.Fail || !strings.Contains(got.Detail, "NTFY_TOKEN") {
			t.Errorf("notify = %s %q, want fail naming NTFY_TOKEN", got.Status, got.Detail)
		}
	})
}

// TestQueueToken see SCENARIOS AC-5: unconfigured is off; configured fails only when the variable is empty.
func TestQueueToken(t *testing.T) {
	withQueue := func(files map[string]string) { files["fanin.yaml"] += "queue_token_env: FANIN_QUEUE_TOKEN\n" }
	t.Run("AC-5_unconfigured_is_off", func(t *testing.T) {
		got := find(t, run(t, writeConfig(t, nil), healthy(), env), doctor.CheckQueueToken, "")
		if got.Status != doctor.Skip || !strings.Contains(got.Detail, "off") {
			t.Errorf("queue-token = %s %q, want skip naming off", got.Status, got.Detail)
		}
	})
	t.Run("AC-5_set_is_ok_without_the_value", func(t *testing.T) {
		getenv := func(name string) string {
			if name == "FANIN_QUEUE_TOKEN" {
				return "queue-doctor-secret"
			}
			return env(name)
		}
		got := find(t, run(t, writeConfig(t, withQueue), healthy(), getenv), doctor.CheckQueueToken, "")
		if got.Status != doctor.OK || strings.Contains(got.Detail, "queue-doctor-secret") {
			t.Errorf("queue-token = %s %q, want ok without the token", got.Status, got.Detail)
		}
	})
	t.Run("AC-5_empty_variable_fails", func(t *testing.T) {
		got := find(t, run(t, writeConfig(t, withQueue), healthy(), env), doctor.CheckQueueToken, "")
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "FANIN_QUEUE_TOKEN") {
			t.Errorf("queue-token = %s %q, want fail naming FANIN_QUEUE_TOKEN", got.Status, got.Detail)
		}
	})
}

// see SCENARIOS GH-54
func TestTokenScope(t *testing.T) {
	const scopesCmd = "gh api -i user"
	rows := func(t *testing.T, workflows bool, scopes string, fail error) []doctor.Result {
		t.Helper()
		repo := t.TempDir()
		if workflows {
			path := filepath.Join(repo, ciWorkflow)
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("jobs:\n  t:\n    timeout-minutes: 5\n    runs-on: x\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		dir := writeConfig(t, func(f map[string]string) {
			f["projects/alpha.yaml"] = "path: " + repo + "\nhost: local\nforge: github\nbase: main\nmax_parallel: 1\n"
		})
		r := healthy()
		r.answers[scopesCmd] = "HTTP/2.0 200 OK\r\n" + scopes + "\r\n\r\n{}"
		if fail != nil {
			r.fails = map[string]error{scopesCmd: fail}
		}
		return run(t, dir, r, env)
	}
	t.Run("GH-54_a_token_without_workflow_fails_for_a_repo_with_workflows_and_names_the_fix", func(t *testing.T) {
		got := find(t, rows(t, true, "X-Oauth-Scopes: repo, read:org", nil), doctor.CheckTokenScope, projAlpha)
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "workflow") || !strings.Contains(got.Detail, "gh auth refresh") {
			t.Errorf("token-scope = %s %q, want fail naming the workflow scope and the refresh", got.Status, got.Detail)
		}
	})
	t.Run("GH-54_a_token_with_workflow_is_ok", func(t *testing.T) {
		got := find(t, rows(t, true, "X-Oauth-Scopes: repo, workflow", nil), doctor.CheckTokenScope, projAlpha)
		if got.Status != doctor.OK {
			t.Errorf("token-scope = %s %q, want ok", got.Status, got.Detail)
		}
	})
	t.Run("GH-54_a_repo_without_workflows_gets_no_row", func(t *testing.T) {
		for _, r := range rows(t, false, "X-Oauth-Scopes: repo", nil) {
			if r.Check == doctor.CheckTokenScope {
				t.Errorf("row %+v, want none without .github/workflows", r)
			}
		}
	})
	t.Run("GH-54_a_token_that_reports_no_scopes_is_skipped_not_passed", func(t *testing.T) {
		got := find(t, rows(t, true, "Content-Type: application/json", nil), doctor.CheckTokenScope, projAlpha)
		if got.Status != doctor.Skip {
			t.Errorf("token-scope = %s %q, want skip", got.Status, got.Detail)
		}
	})
	t.Run("GH-54_an_unreadable_scope_call_fails", func(t *testing.T) {
		got := find(t, rows(t, true, "", errors.New("exit 1")), doctor.CheckTokenScope, projAlpha)
		if got.Status != doctor.Fail {
			t.Errorf("token-scope = %s %q, want fail", got.Status, got.Detail)
		}
	})
}

// TestStoreEventsOB26 see SCENARIOS OB-26: the store-events row names the database size and the events of the last
// hour per type, and leaves older events out.
func TestStoreEventsOB26(t *testing.T) {
	dir := writeConfig(t, nil)
	st, err := store.Open(context.Background(), filepath.Join(dir, "fanin.db"), clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	err = st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t", Shape: model.ShapePR}); err != nil {
			return err
		}
		for i := range 5 {
			at := now
			if i < 2 {
				at = now.Add(-3 * time.Hour)
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "t1", At: at, Detail: "x"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	got := find(t, run(t, dir, healthy(), env), doctor.CheckStoreEvents, "")
	if got.Status != doctor.OK || !strings.Contains(got.Detail, "progress 3") || !strings.Contains(got.Detail, "db ") {
		t.Errorf("store-events = %s %q; want ok naming the db size and progress 3 in the last hour", got.Status, got.Detail)
	}
	for _, want := range []string{"free ", "wal ", "rows events "} {
		if !strings.Contains(got.Detail, want) {
			t.Errorf("store-events = %q; want it to name %q (SCENARIOS OB-27)", got.Detail, want)
		}
	}
}

// TestStoreAutoVacuumSQ33 see SCENARIOS SQ-33: the store-events row reports the auto_vacuum mode.
func TestStoreAutoVacuumSQ33(t *testing.T) {
	dir := writeConfig(t, nil)
	st, err := store.Open(context.Background(), filepath.Join(dir, "fanin.db"), clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	got := find(t, run(t, dir, healthy(), env), doctor.CheckStoreEvents, "")
	if !strings.Contains(got.Detail, "auto_vacuum incremental") {
		t.Errorf("store-events = %q; want the auto_vacuum mode", got.Detail)
	}
}

// TestStoreBackupsSQ11 see SCENARIOS SQ-11: doctor lists the pre-migration backups and their total size.
func TestStoreBackupsSQ11(t *testing.T) {
	dir := writeConfig(t, nil)
	db := filepath.Join(dir, "fanin.db")
	st, err := store.Open(context.Background(), db, clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	env := func(string) string { return "" }
	got := find(t, run(t, dir, healthy(), env), doctor.CheckStoreBackups, "")
	if got.Status != doctor.OK || !strings.Contains(got.Detail, "no pre-migration backups") {
		t.Errorf("store-backups = %s %q; want ok without backups", got.Status, got.Detail)
	}
	for _, n := range []string{".pre-1-to-2.bak", ".pre-2-to-3.bak"} {
		if err := os.WriteFile(db+n, make([]byte, 2048), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got = find(t, run(t, dir, healthy(), env), doctor.CheckStoreBackups, "")
	for _, w := range []string{"2 files", "4.0 KiB total", "fanin.db.pre-1-to-2.bak"} {
		if got.Status != doctor.OK || !strings.Contains(got.Detail, w) {
			t.Errorf("store-backups = %s %q; want ok naming %q", got.Status, got.Detail, w)
		}
	}
}

// TestStoreArchiveOB44 see SCENARIOS OB-44: doctor lists the archive files, their size and the archived tasks.
func TestStoreArchiveOB44(t *testing.T) {
	dir := writeConfig(t, nil)
	db := filepath.Join(dir, "fanin.db")
	st, err := store.Open(context.Background(), db, clock.Real{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	env := func(string) string { return "" }
	got := find(t, run(t, dir, healthy(), env), doctor.CheckStoreArchive, "")
	if got.Status != doctor.OK || !strings.Contains(got.Detail, "0 archived tasks in 0 files") {
		t.Errorf("store-archive = %s %q; want ok and empty", got.Status, got.Detail)
	}
	if err := (archive.Dir{Path: archive.DirOf(db)}).Merge("alpha-2026-11"+archive.FileSuffix,
		[]archive.Line{{Task: "alpha-1", Project: "alpha"}}); err != nil {
		t.Fatal(err)
	}
	got = find(t, run(t, dir, healthy(), env), doctor.CheckStoreArchive, "")
	if got.Status != doctor.OK || !strings.Contains(got.Detail, "in 1 files") || !strings.Contains(got.Detail, "B total") {
		t.Errorf("store-archive = %s %q; want one file and its size", got.Status, got.Detail)
	}
	if err := os.RemoveAll(archive.DirOf(db)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive.DirOf(db), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got = find(t, run(t, dir, healthy(), env), doctor.CheckStoreArchive, "")
	if got.Status != doctor.Fail {
		t.Errorf("store-archive with an unreadable directory = %s %q; want fail", got.Status, got.Detail)
	}
}

// storeState is what a doctor run must leave alone: the schema version, the auto_vacuum mode and the event rows.
type storeState struct{ Version, AutoVacuum, Events int }

// rawStore runs fn on a plain connection to the database at path.
func rawStore(t *testing.T, path string, fn func(db *sql.DB) error) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if err := errors.Join(fn(db), db.Close()); err != nil {
		t.Fatal(err)
	}
}

func readStore(t *testing.T, path string) (got storeState, raw []byte) {
	t.Helper()
	rawStore(t, path, func(db *sql.DB) error {
		return errors.Join(db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&got.Version),
			db.QueryRow(`PRAGMA auto_vacuum`).Scan(&got.AutoVacuum), db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&got.Events))
	})
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return got, raw
}

// TestStoreReadOnlySQ55 see SCENARIOS SQ-55: a deploy runs the new doctor while the old fanind still runs, so doctor
// never migrates or compacts; a pending migration is a warning, a newer schema and a damaged file fail.
func TestStoreReadOnlySQ55(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		want         doctor.Status
		detail       string
	}{
		{"SQ-55_older_schema_warns", `DELETE FROM schema_migrations WHERE version = (SELECT MAX(version) FROM schema_migrations)`,
			doctor.Warn, "start fanind once to migrate"},
		{"SQ-55_newer_schema_fails", `INSERT INTO schema_migrations (version, name) SELECT MAX(version) + 1, 'newer' FROM schema_migrations`,
			doctor.Fail, "upgrade fanin"},
		{"SQ-55_current_schema_is_not_compacted", `SELECT 1`, doctor.OK, "fanin.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeConfig(t, nil)
			path := filepath.Join(dir, "fanin.db")
			st, err := store.Open(context.Background(), path, clock.Real{})
			if err != nil {
				t.Fatal(err)
			}
			err = st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t", Shape: model.ShapePR}); err != nil {
					return err
				}
				for range 3 {
					if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventQueueWaiting, Project: projAlpha, TaskID: "t1", At: time.Now(), Detail: "x"}); err != nil {
						return err
					}
				}
				return nil
			})
			if err := errors.Join(err, st.Close()); err != nil {
				t.Fatal(err)
			}
			rawStore(t, path, func(db *sql.DB) error {
				for _, stmt := range []string{tc.change, `PRAGMA auto_vacuum = 0`, `VACUUM`} {
					if _, err := db.Exec(stmt); err != nil {
						return err
					}
				}
				return nil
			})
			before, rawBefore := readStore(t, path)
			if before.AutoVacuum != store.AutoVacuumNone || before.Events < 3 {
				t.Fatalf("store before doctor = %+v, want mode 0 and the repeated events", before)
			}

			res := run(t, dir, healthy(), env)
			if got := find(t, res, doctor.CheckStore, ""); got.Status != tc.want || !strings.Contains(got.Detail, tc.detail) {
				t.Errorf("store = %s %q, want %s naming %q", got.Status, got.Detail, tc.want, tc.detail)
			}
			if failed := doctor.Failed(res) > 0; failed != (tc.want == doctor.Fail) {
				t.Errorf("a failed row = %t, want %t: %+v", failed, !failed, res)
			}
			after, rawAfter := readStore(t, path)
			if d := cmp.Diff(before, after); d != "" {
				t.Errorf("doctor changed the store (-before +after):\n%s", d)
			}
			if !bytes.Equal(rawBefore, rawAfter) {
				t.Error("doctor wrote to the database file")
			}
			if baks, err := store.ListMigrationBackups(path); err != nil || len(baks) > 0 {
				t.Errorf("migration backups = %v, %v; want none", baks, err)
			}
		})
	}

	t.Run("SQ-55_damaged_file_fails", func(t *testing.T) {
		dir := writeConfig(t, nil)
		path := filepath.Join(dir, "fanin.db")
		var root, size int64
		rawStore(t, path, func(db *sql.DB) error {
			return errors.Join(db.QueryRow(`SELECT rootpage FROM sqlite_master WHERE name = 'tasks'`).Scan(&root),
				db.QueryRow(`PRAGMA page_size`).Scan(&size))
		})
		_, raw := readStore(t, path)
		copy(raw[(root-1)*size:root*size], bytes.Repeat([]byte{0xff}, int(size)))
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := find(t, run(t, dir, healthy(), env), doctor.CheckStore, ""); got.Status != doctor.Fail || !strings.Contains(got.Detail, store.RestoreDoc) {
			t.Errorf("store = %s %q, want fail naming the restore section", got.Status, got.Detail)
		}
	})
}
