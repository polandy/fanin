package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// headRunsJSON lists two active pull_request runs, an ended one, a push run and one on the base branch.
const headRunsJSON = `[{"databaseId":7,"attempt":1,"event":"pull_request","headBranch":"feat/x","status":"queued","conclusion":""},` +
	`{"databaseId":8,"attempt":1,"event":"pull_request","headBranch":"feat/x","status":"in_progress","conclusion":""},` +
	`{"databaseId":9,"attempt":1,"event":"pull_request","headBranch":"feat/x","status":"completed","conclusion":"failure"},` +
	`{"databaseId":10,"attempt":1,"event":"push","headBranch":"feat/x","status":"queued","conclusion":""},` +
	`{"databaseId":11,"attempt":1,"event":"pull_request","headBranch":"main","status":"queued","conclusion":""}]`

// giteaTokenEnv names the token of the Gitea forge a test configures.
const giteaTokenEnv = "TEST_GITEA_TOKEN"

var headRunsArgv = strings.Fields("gh run list --repo " + ghRepo + " --commit " + outageHead +
	" --limit 100 --json databaseId,attempt,event,headBranch,status,conclusion")

// jobsArgv reads the jobs of run id.
func jobsArgv(id int64) []string {
	return append(runArgv("view", id), "--json", "attempt,conclusion,updatedAt,jobs")
}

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

// see SCENARIOS GH-121, GH-122
func TestDaemonActiveRuns(t *testing.T) {
	t.Run("GH-121_only_the_unfinished_pull_request_runs_of_the_head_are_named", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: headRunsJSON})
		expectView(r, ghView("SUCCESS"))
		ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead)
		if diff := cmp.Diff([]forge.RunAttempt{{ID: 7, Attempt: 1}, {ID: 8, Attempt: 1}}, ids); err != nil || diff != "" {
			t.Errorf("ActiveRuns err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("GH-122_a_head_the_PR_moved_past_has_none", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: headRunsJSON})
		expectView(r, strings.ReplaceAll(ghView("SUCCESS"), outageHead, "def456"))
		if ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead); err != nil || len(ids) != 0 {
			t.Errorf("ActiveRuns = %v, %v; want none", ids, err)
		}
	})
	t.Run("GH-122_a_head_without_an_active_run_reads_no_PR", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: "[]"})
		if ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead); err != nil || len(ids) != 0 {
			t.Errorf("ActiveRuns = %v, %v; want none", ids, err)
		}
	})
	t.Run("GH-121_an_unreadable_run_list_is_an_error", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		if ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("ActiveRuns = %v, %v; want ErrNetwork", ids, err)
		}
	})
	t.Run("GH-122_a_forge_that_cannot_cancel_runs_has_none", func(t *testing.T) {
		f, p := giteaSeam(t)
		if ids, err := f.ActiveRuns(t.Context(), p, ghPRNumber, outageHead); err != nil || len(ids) != 0 {
			t.Errorf("ActiveRuns = %v, %v; want none and no error", ids, err)
		}
	})
}

// see SCENARIOS GH-121
func TestDaemonCancelRun(t *testing.T) {
	t.Run("GH-121_the_run_is_cancelled", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(runArgv("cancel", 7), testutil.Reply{})
		if accepted, err := f.CancelRun(t.Context(), p, 7); err != nil || !accepted {
			t.Errorf("CancelRun = %v, %v; want it accepted", accepted, err)
		}
	})
	t.Run("GH-121_a_forge_that_cannot_cancel_is_an_error", func(t *testing.T) {
		f, p := giteaSeam(t)
		if accepted, err := f.CancelRun(t.Context(), p, 7); accepted || !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("CancelRun = %v, %v; want ErrInvalidRequest", accepted, err)
		}
	})
}

// see SCENARIOS GH-123
func TestDaemonRerunCancelled(t *testing.T) {
	const ended = `[{"databaseId":7,"attempt":1,"event":"pull_request","headBranch":"feat/x","status":"completed","conclusion":"cancelled"},` +
		`{"databaseId":8,"attempt":1,"event":"pull_request","headBranch":"feat/x","status":"completed","conclusion":"failure"}]`
	ids := []forge.RunAttempt{{ID: 7, Attempt: 1}, {ID: 8, Attempt: 1}}
	jobs := func(minute, conclusion string, js string) testutil.Reply {
		return testutil.Reply{Stdout: `{"attempt":1,"conclusion":"` + conclusion + `","updatedAt":"2026-07-01T10:` + minute + `:00Z","jobs":[` + js + `]}`}
	}
	const failedAlone = `{"name":"unit","conclusion":"failure","startedAt":"2026-07-01T10:00:00Z","completedAt":"2026-07-01T10:04:00Z"}`
	cancelled := jobs("06", "cancelled", "")
	endAt := func(minute int) time.Time { return time.Date(2026, 7, 1, 10, minute, 0, 0, time.UTC) }
	stopped := gate.StoppedCI{Head: outageHead, All: ids, Runs: ids, At: endAt(4)}
	t.Run("GH-123_only_the_runs_that_ended_cancelled_run_again", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(jobsArgv(7), cancelled)
		r.Expect(jobsArgv(8), jobs("09", "failure", failedAlone))
		r.Expect(runArgv("rerun", 7), testutil.Reply{})
		got, done, err := f.RerunCancelled(t.Context(), p, stopped)
		if diff := cmp.Diff(sched.CIRerun{Runs: []int64{7}, Ended: endAt(6)}, got); err != nil || !done || diff != "" {
			t.Errorf("RerunCancelled done %v err %v (-want +got):\n%s", done, err, diff)
		}
	})
	t.Run("GH-123_a_run_the_cancel_turned_into_a_failure_runs_again", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(jobsArgv(7), cancelled)
		r.Expect(jobsArgv(8), jobs("07", "failure", `{"name":"unit","conclusion":"cancelled","startedAt":"2026-07-01T10:00:00Z","completedAt":"2026-07-01T10:05:00Z"},`+
			`{"name":"test","conclusion":"failure","startedAt":"2026-07-01T10:05:01Z","completedAt":"2026-07-01T10:05:03Z"}`))
		r.Expect(runArgv("rerun", 7), testutil.Reply{})
		r.Expect(runArgv("rerun", 8), testutil.Reply{})
		got, done, err := f.RerunCancelled(t.Context(), p, stopped)
		if diff := cmp.Diff(sched.CIRerun{Runs: []int64{7, 8}, Ended: endAt(7)}, got); err != nil || !done || diff != "" {
			t.Errorf("RerunCancelled done %v err %v (-want +got):\n%s", done, err, diff)
		}
	})
	t.Run("GH-123_a_cancelled_run_with_a_job_that_failed_by_itself_stays_red", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(jobsArgv(7), jobs("06", "cancelled", failedAlone+
			`,{"name":"e2e","conclusion":"cancelled","startedAt":"2026-07-01T10:00:00Z","completedAt":"2026-07-01T10:05:00Z"}`))
		r.Expect(jobsArgv(8), jobs("09", "failure", failedAlone))
		if got, done, err := f.RerunCancelled(t.Context(), p, stopped); err != nil || !done || len(got.Runs) != 0 ||
			!slices.Equal(got.Lost, []int64{7}) {
			t.Errorf("RerunCancelled = %+v, %v, %v; want run 7 lost and no rerun", got, done, err)
		}
	})
	t.Run("GH-124_a_run_with_a_job_cancelled_before_the_stop_does_not_run_again", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(jobsArgv(7), jobs("06", "cancelled",
			`{"name":"e2e","conclusion":"cancelled","startedAt":"2026-07-01T10:00:00Z","completedAt":"2026-07-01T10:03:00Z"}`))
		r.Expect(jobsArgv(8), jobs("09", "failure", failedAlone))
		if got, done, err := f.RerunCancelled(t.Context(), p, stopped); err != nil || !done || len(got.Runs) != 0 ||
			!slices.Equal(got.Lost, []int64{7}) {
			t.Errorf("RerunCancelled = %+v, %v, %v; want run 7 lost and no rerun", got, done, err)
		}
	})
	t.Run("GH-124_a_later_attempt_than_the_stopped_one_does_not_run_again", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(jobsArgv(7), testutil.Reply{Stdout: strings.Replace(cancelled.Stdout, `"attempt":1`, `"attempt":2`, 1)})
		r.Expect(jobsArgv(8), jobs("09", "failure", failedAlone))
		if got, done, err := f.RerunCancelled(t.Context(), p, stopped); err != nil || !done || len(got.Runs) != 0 ||
			!slices.Equal(got.Lost, []int64{7}) {
			t.Errorf("RerunCancelled = %+v, %v, %v; want run 7 lost and no rerun", got, done, err)
		}
	})
	t.Run("GH-124_a_run_without_a_known_accept_is_lost_when_it_ended_cancelled_and_nothing_runs_again", func(t *testing.T) {
		const both = `{"name":"unit","conclusion":"cancelled","startedAt":"2026-07-01T10:00:00Z","completedAt":"2026-07-01T10:05:00Z"},` +
			`{"name":"test","conclusion":"failure","startedAt":"2026-07-01T10:05:01Z","completedAt":"2026-07-01T10:05:03Z"}`
		for _, tc := range []struct {
			accepted, lost []int64
			second         testutil.Reply
		}{
			{nil, []int64{7, 8}, jobs("07", "failure", both)},
			{[]int64{7}, []int64{8}, jobs("07", "failure", both)},
			{[]int64{8}, []int64{7}, jobs("07", "failure", both)},
			{nil, []int64{7}, jobs("09", "failure", failedAlone)},
		} {
			f, p, r := ciSeam(t)
			r.Expect(originArgv, origin)
			r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
			r.Expect(jobsArgv(7), cancelled)
			r.Expect(jobsArgv(8), tc.second)
			st := stopped
			st.Runs = nil
			for _, id := range tc.accepted {
				st.Runs = append(st.Runs, forge.RunAttempt{ID: id, Attempt: 1})
			}
			got, done, err := f.RerunCancelled(t.Context(), p, st)
			if diff := cmp.Diff(sched.CIRerun{Lost: tc.lost}, got); err != nil || !done || diff != "" {
				t.Errorf("RerunCancelled with %v accepted: done %v err %v (-want +got):\n%s", tc.accepted, done, err, diff)
			}
		}
	})
	t.Run("GH-124_a_run_without_a_known_accept_that_succeeded_is_released", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: strings.NewReplacer(`"cancelled"`, `"success"`, `"failure"`, `"success"`).Replace(ended)})
		st := stopped
		st.Runs = nil
		if got, done, err := f.RerunCancelled(t.Context(), p, st); err != nil || !done || len(got.Runs)+len(got.Lost) != 0 {
			t.Errorf("RerunCancelled = %+v, %v, %v; want both runs released", got, done, err)
		}
	})
	t.Run("GH-124_a_listed_attempt_older_than_the_stopped_one_is_unreadable", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		st := stopped
		st.All = []forge.RunAttempt{{ID: 7, Attempt: 2}}
		if got, done, err := f.RerunCancelled(t.Context(), p, st); !errors.Is(err, forge.ErrUnreadable) || done {
			t.Errorf("RerunCancelled = %+v, %v, %v; want ErrUnreadable", got, done, err)
		}
	})
	t.Run("GH-123_unreadable_jobs_of_a_failed_run_rerun_nothing", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(jobsArgv(7), cancelled)
		r.Expect(jobsArgv(8), testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		if got, done, err := f.RerunCancelled(t.Context(), p, stopped); !errors.Is(err, forge.ErrNetwork) || done {
			t.Errorf("RerunCancelled = %v, %v, %v; want ErrNetwork", got, done, err)
		}
	})
	t.Run("GH-123_nothing_runs_again_while_one_run_has_not_ended", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: strings.Replace(ended, `"completed","conclusion":"failure"`,
			`"in_progress","conclusion":""`, 1)})
		if got, done, err := f.RerunCancelled(t.Context(), p, stopped); err != nil || done || len(got.Runs) != 0 {
			t.Errorf("RerunCancelled = %v, %v, %v; want none and not done", got, done, err)
		}
	})
	t.Run("GH-123_a_recorded_run_the_forge_does_not_list_is_an_error", func(t *testing.T) {
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: "[]"})
		if _, done, err := f.RerunCancelled(t.Context(), p, stopped); !errors.Is(err, forge.ErrNotFound) || done {
			t.Errorf("RerunCancelled done %v err %v; want ErrNotFound", done, err)
		}
	})
	t.Run("GH-123_a_failed_read_or_rerun_is_an_error", func(t *testing.T) {
		bad := testutil.Reply{ExitCode: 1, Stderr: ghBadGateway}
		f, p, r := ciSeam(t)
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, bad)
		if _, done, err := f.RerunCancelled(t.Context(), p, stopped); !errors.Is(err, forge.ErrNetwork) || done {
			t.Errorf("RerunCancelled on a failed read: done %v err %v; want ErrNetwork", done, err)
		}
		r.Expect(originArgv, origin)
		r.Expect(headRunsArgv, testutil.Reply{Stdout: ended})
		r.Expect(jobsArgv(7), cancelled)
		r.Expect(jobsArgv(8), jobs("09", "failure", failedAlone))
		r.Expect(runArgv("rerun", 7), bad)
		if _, done, err := f.RerunCancelled(t.Context(), p, stopped); !errors.Is(err, forge.ErrNetwork) || done {
			t.Errorf("RerunCancelled on a failed rerun: done %v err %v; want ErrNetwork", done, err)
		}
	})
	t.Run("GH-123_a_forge_that_cannot_rerun_is_an_error", func(t *testing.T) {
		f, p := giteaSeam(t)
		if _, _, err := f.RerunCancelled(t.Context(), p, stopped); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("RerunCancelled = %v, want ErrInvalidRequest", err)
		}
	})
}

// see SCENARIOS GH-123
func TestReviewRequestStoppedCI(t *testing.T) {
	// stop records a stop of outageHead whose cancel the forge accepted for runs.
	stop := func(t *testing.T, st *store.Store, runs string) {
		t.Helper()
		err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			for _, ev := range []model.Event{
				{Type: model.EventCICancelled, Attrs: model.Attrs{model.AttrHead: outageHead, model.AttrRuns: "7",
					model.AttrAttempts: "1"}},
				{Type: model.EventCICancelAccepted, Attrs: model.Attrs{model.AttrHead: outageHead, model.AttrRuns: runs,
					model.AttrAttempts: "1"}}} {
				ev.Project, ev.TaskID = projectBeta, reviewRun.TaskID
				if _, err := tx.AppendEvent(ctx, ev); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Run("GH-123_the_review_request_names_the_CI_fanind_stopped", func(t *testing.T) {
		rv, _, _ := keyedReviewer(t, "")
		stop(t, rv.st, "7")
		req, err := rv.request(t.Context(), config.Project{Name: projectBeta}, reviewRun, ghPRNumber)
		if err != nil || len(req.Stopped) != 1 || !slices.Equal(req.Stopped.Of(outageHead).Runs, []forge.RunAttempt{{ID: 7, Attempt: 1}}) {
			t.Errorf("request stopped CI = %+v, %v; want run 7 of %s", req.Stopped, err, outageHead)
		}
	})
	t.Run("GH-123_unreadable_run_ids_are_an_error", func(t *testing.T) {
		rv, _, _ := keyedReviewer(t, "")
		stop(t, rv.st, "seven")
		if req, err := rv.request(t.Context(), config.Project{Name: projectBeta}, reviewRun, ghPRNumber); err == nil {
			t.Errorf("request = %+v, nil; want an error", req.Stopped)
		}
	})
}
