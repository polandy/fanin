package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// headRunsJSON lists two active pull_request runs, an ended one, a push run and one on the base branch.
const headRunsJSON = `[{"databaseId":7,"event":"pull_request","headBranch":"feat/x","status":"queued","conclusion":""},` +
	`{"databaseId":8,"event":"pull_request","headBranch":"feat/x","status":"in_progress","conclusion":""},` +
	`{"databaseId":9,"event":"pull_request","headBranch":"feat/x","status":"completed","conclusion":"failure"},` +
	`{"databaseId":10,"event":"push","headBranch":"feat/x","status":"queued","conclusion":""},` +
	`{"databaseId":11,"event":"pull_request","headBranch":"main","status":"queued","conclusion":""}]`

// giteaTokenEnv names the token of the Gitea forge a test configures.
const giteaTokenEnv = "TEST_GITEA_TOKEN"

var headRunsArgv = strings.Fields("gh run list --repo " + ghRepo + " --commit " + outageHead +
	" --limit 100 --json databaseId,event,headBranch,status,conclusion")

func runArgv(verb string, id int64) []string {
	return []string{"gh", "run", verb, strconv.FormatInt(id, 10), ghRepoFlag, ghRepo}
}

// ciSeam is a GitHub forge seam over a recording runner and its project.
func ciSeam(t *testing.T) (*forges, config.Project, *testutil.RecordingRunner) {
	t.Helper()
	f, cfg, r, err := forgeSeam(t, faninConfig(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	return f, betaOf(t, cfg), r
}

// giteaSeam is ciSeam on a Gitea forge, which can neither cancel nor rerun a run.
func giteaSeam(t *testing.T) (*forges, config.Project) {
	t.Helper()
	dir := faninConfig(t)
	for file, edit := range map[string]func(string) string{
		"forges.yaml": func(string) string {
			return "forges:\n  github:\n    kind: github\n    token_env: GH_TOKEN\n" +
				"  forgejo:\n    kind: gitea\n    url: https://git.example.com\n    token_env: TEST_GITEA_TOKEN\n"
		},
		filepath.Join("projects", projectBeta+".yaml"): func(s string) string {
			return strings.Replace(s, "forge: github", "forge: forgejo", 1)
		},
	} {
		path := filepath.Join(dir, file)
		old, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(edit(string(old))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, cfg, _, err := forgeSeam(t, dir, map[string]string{giteaTokenEnv: "x"})
	if err != nil {
		t.Fatal(err)
	}
	return f, betaOf(t, cfg)
}

// see SCENARIOS GH-118, GH-119
func TestDaemonActiveRuns(t *testing.T) {
	t.Run("GH-118_only_the_unfinished_pull_request_runs_of_the_head_are_named", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: headRunsJSON})
		r.Expect(viewArgv, testutil.Reply{Stdout: ghView("SUCCESS")})
		ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead)
		if diff := cmp.Diff([]int64{7, 8}, ids); err != nil || diff != "" {
			t.Errorf("ActiveRuns err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("GH-119_a_head_the_PR_moved_past_has_none", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: headRunsJSON})
		r.Expect(viewArgv, testutil.Reply{Stdout: strings.ReplaceAll(ghView("SUCCESS"), outageHead, "def456")})
		if ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead); err != nil || len(ids) != 0 {
			t.Errorf("ActiveRuns = %v, %v; want none", ids, err)
		}
	})
	t.Run("GH-119_a_head_without_an_active_run_reads_no_PR", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: "[]"})
		if ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead); err != nil || len(ids) != 0 {
			t.Errorf("ActiveRuns = %v, %v; want none", ids, err)
		}
	})
	t.Run("GH-118_an_unreadable_run_list_is_an_error", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		if ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("ActiveRuns = %v, %v; want ErrNetwork", ids, err)
		}
	})
	t.Run("GH-119_a_forge_that_cannot_cancel_runs_has_none", func(t *testing.T) {
		f, p := giteaSeam(t)
		if ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead); err != nil || len(ids) != 0 {
			t.Errorf("ActiveRuns = %v, %v; want none and no error", ids, err)
		}
	})
}

// see SCENARIOS GH-118
func TestDaemonCancelRun(t *testing.T) {
	t.Run("GH-118_the_run_is_cancelled", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(runArgv("cancel", 7), testutil.Reply{})
		if err := f.CancelRun(t.Context(), p, 7); err != nil {
			t.Errorf("CancelRun = %v", err)
		}
	})
	t.Run("GH-118_a_forge_that_cannot_cancel_is_an_error", func(t *testing.T) {
		f, p := giteaSeam(t)
		if err := f.CancelRun(t.Context(), p, 7); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("CancelRun = %v, want ErrInvalidRequest", err)
		}
	})
}

// see SCENARIOS GH-120
func TestDaemonRerunCancelled(t *testing.T) {
	const ended = `[{"databaseId":7,"event":"pull_request","headBranch":"feat/x","status":"completed","conclusion":"cancelled"},` +
		`{"databaseId":8,"event":"pull_request","headBranch":"feat/x","status":"completed","conclusion":"failure"}]`
	ids := []int64{7, 8}
	t.Run("GH-120_only_the_runs_that_ended_cancelled_run_again", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(runArgv("rerun", 7), testutil.Reply{})
		got, done, err := f.RerunCancelled(t.Context(), p, outageHead, ids)
		if diff := cmp.Diff([]int64{7}, got); err != nil || !done || diff != "" {
			t.Errorf("RerunCancelled done %v err %v (-want +got):\n%s", done, err, diff)
		}
	})
	t.Run("GH-120_nothing_runs_again_while_one_run_has_not_ended", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: strings.Replace(ended, `"completed","conclusion":"failure"`,
			`"in_progress","conclusion":""`, 1)})
		if got, done, err := f.RerunCancelled(t.Context(), p, outageHead, ids); err != nil || done || len(got) != 0 {
			t.Errorf("RerunCancelled = %v, %v, %v; want none and not done", got, done, err)
		}
	})
	t.Run("GH-120_a_recorded_run_the_forge_does_not_list_is_an_error", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: "[]"})
		if _, done, err := f.RerunCancelled(t.Context(), p, outageHead, ids); !errors.Is(err, forge.ErrNotFound) || done {
			t.Errorf("RerunCancelled done %v err %v; want ErrNotFound", done, err)
		}
	})
	t.Run("GH-120_a_failed_read_or_rerun_is_an_error", func(t *testing.T) {
		bad := testutil.Reply{ExitCode: 1, Stderr: ghBadGateway}
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, bad)
		if _, done, err := f.RerunCancelled(t.Context(), p, outageHead, ids); !errors.Is(err, forge.ErrNetwork) || done {
			t.Errorf("RerunCancelled on a failed read: done %v err %v; want ErrNetwork", done, err)
		}
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(runArgv("rerun", 7), bad)
		if _, done, err := f.RerunCancelled(t.Context(), p, outageHead, ids); !errors.Is(err, forge.ErrNetwork) || done {
			t.Errorf("RerunCancelled on a failed rerun: done %v err %v; want ErrNetwork", done, err)
		}
	})
	t.Run("GH-120_a_forge_that_cannot_rerun_is_an_error", func(t *testing.T) {
		f, p := giteaSeam(t)
		if _, _, err := f.RerunCancelled(t.Context(), p, outageHead, ids); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("RerunCancelled = %v, want ErrInvalidRequest", err)
		}
	})
}
