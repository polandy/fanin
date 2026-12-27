package github_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	workflow      = "docker.yml"
	flagJSON      = "--json"
	flagCommit    = "--commit"
	flagLogFailed = "--log-failed"
	runID         = 4711
	notJSON       = "not json"
)

var (
	runListArgv = []string{"gh", verbRun, verbList, flagRepo, repo, "--workflow", workflow, flagCommit, headSHA,
		flagLimit, "1", flagJSON, "databaseId"}
	runWatchArgv = []string{"gh", verbRun, "watch", "4711", flagRepo, repo, "--exit-status"}
)

func TestLatestRun(t *testing.T) {
	t.Run("DR-1_newest_run_of_the_workflow_on_the_commit", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(runListArgv, testutil.Reply{Stdout: `[{"databaseId":4711}]`})
		got, err := c.LatestRun(context.Background(), repo, workflow, headSHA)
		if err != nil || got != runID {
			t.Fatalf("LatestRun = %d, %v; want %d", got, err, runID)
		}
	})

	cases := []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"DR-2_no_run_yet_is_not_found", testutil.Reply{Stdout: `[]`}, forge.ErrNotFound},
		{"DR-2_network_failure", testutil.Reply{ExitCode: 1, Stderr: netStderr}, forge.ErrNetwork},
		{"DR-2_unreadable_answer", testutil.Reply{Stdout: notJSON}, nil},
		{"DR-2_zero_run_id", testutil.Reply{Stdout: `[{"databaseId":0}]`}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(runListArgv, tc.reply)
			_, err := c.LatestRun(context.Background(), repo, workflow, headSHA)
			if err == nil {
				t.Fatal("LatestRun succeeded; want an error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("err = %v; want %v", err, tc.want)
			}
		})
	}
}

func TestWatchRun(t *testing.T) {
	cases := []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"DR-1_successful_run", testutil.Reply{}, nil},
		{"DR-2_failed_run", testutil.Reply{ExitCode: 1, Stderr: "run 4711 failed"}, forge.ErrRunFailed},
		{"DR-2_network_failure_is_not_a_failed_run", testutil.Reply{ExitCode: 1, Stderr: netStderr}, forge.ErrNetwork},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(runWatchArgv, tc.reply)
			err := c.WatchRun(context.Background(), repo, runID)
			if !errors.Is(err, tc.want) {
				t.Errorf("WatchRun = %v; want %v", err, tc.want)
			}
		})
	}
}

var _ forge.Workflows = (*github.Client)(nil)

func TestFailedLog(t *testing.T) {
	listArgv := []string{"gh", verbRun, verbList, flagRepo, repo, flagCommit, headSHA, flagLimit, "20", flagJSON,
		"databaseId,conclusion"}
	viewArgv := []string{"gh", verbRun, verbView, "2", flagRepo, repo, flagLogFailed}
	const runs = `[{"databaseId":3,"conclusion":""},{"databaseId":2,"conclusion":"failure"},{"databaseId":1,"conclusion":"success"}]`

	t.Run("GH-9_the_failed_step_log_is_cut_to_its_tail_and_redacted", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(listArgv, testutil.Reply{Stdout: runs})
		r.Expect(viewArgv, testutil.Reply{Stdout: strings.Repeat("old line\n", 1000) + "token " + token + "\nFAIL TestX\n"})
		got, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if err != nil {
			t.Fatalf("FailedLog: %v", err)
		}
		if len(got) > forge.FailLogMax || !strings.HasSuffix(got, "FAIL TestX\n") || strings.Contains(got, token) ||
			!strings.Contains(got, forge.Redacted) {
			t.Errorf("FailedLog = %q (%d bytes), want the redacted tail of at most %d bytes", got, len(got), forge.FailLogMax)
		}
	})

	t.Run("GH-38_a_cut_log_keeps_the_timeout_header_and_the_tail", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(listArgv, testutil.Reply{Stdout: runs})
		header := "panic: test timed out after 10m0s\n\trunning tests:\n\t\tTestHung (9m59s)\n"
		dump := strings.Repeat("goroutine 7 [chan receive]:\n", forge.FailLogMax/20)
		r.Expect(viewArgv, testutil.Reply{Stdout: strings.Repeat("--- PASS: TestOk (0.00s)\n", 100) + header + dump +
			"FAIL\texample.com/p\t600s\n"})
		got, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if err != nil {
			t.Fatalf("FailedLog: %v", err)
		}
		if len(got) > forge.FailLogMax || !strings.Contains(got, header) || !strings.HasSuffix(got, "FAIL\texample.com/p\t600s\n") {
			t.Errorf("FailedLog = %d bytes, want the header, the tail and at most %d bytes", len(got), forge.FailLogMax)
		}
	})

	t.Run("GH-101_a_cut_log_says_so_and_stays_within_the_limit", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(listArgv, testutil.Reply{Stdout: runs})
		r.Expect(viewArgv, testutil.Reply{Stdout: strings.Repeat("old line\n", forge.FailLogMax/8) + "--- FAIL: TestX (0.00s)\n"})
		got, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if err != nil {
			t.Fatalf("FailedLog: %v", err)
		}
		if d := digest.Parse(got); len(got) > forge.FailLogMax || !d.Cut || !slices.Equal(d.Tests(), []string{"TestX"}) {
			t.Errorf("FailedLog = %d bytes, cut %t, tests %q; want at most %d bytes marked as cut with TestX", len(got),
				d.Cut, d.Tests(), forge.FailLogMax)
		}
	})

	t.Run("GH-9_a_short_log_comes_whole", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(listArgv, testutil.Reply{Stdout: runs})
		r.Expect(viewArgv, testutil.Reply{Stdout: "FAIL TestX\n"})
		if got, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax); err != nil || got != "FAIL TestX\n" {
			t.Errorf("FailedLog = %q, %v; want the whole log", got, err)
		}
	})

	t.Run("GH-9_no_failed_run_is_not_found", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(listArgv, testutil.Reply{Stdout: `[{"databaseId":1,"conclusion":"success"}]`})
		_, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("FailedLog = %v; want ErrNotFound", err)
		}
	})

	t.Run("GH-74_a_run_that_has_not_concluded_is_pending_not_missing", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(listArgv, testutil.Reply{Stdout: `[{"databaseId":3,"conclusion":""},{"databaseId":1,"conclusion":"success"}]`})
		r.Expect(jobsArgv, testutil.Reply{Stdout: `{"jobs":[]}`})
		_, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if !errors.Is(err, forge.ErrRunPending) || errors.Is(err, forge.ErrNotFound) {
			t.Errorf("FailedLog = %v; want ErrRunPending and not ErrNotFound", err)
		}
	})

	t.Run("GH-74_a_failed_run_far_down_the_list_is_found", func(t *testing.T) {
		c, r := newClient(t)
		var b strings.Builder
		b.WriteString("[")
		for i := 20; i > 2; i-- {
			fmt.Fprintf(&b, `{"databaseId":%d,"conclusion":"success"},`, i+100)
		}
		b.WriteString(`{"databaseId":2,"conclusion":"failure"}]`)
		r.Expect(listArgv, testutil.Reply{Stdout: b.String()})
		r.Expect(viewArgv, testutil.Reply{Stdout: "FAIL TestY\n"})
		if got, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax); err != nil || got != "FAIL TestY\n" {
			t.Errorf("FailedLog = %q, %v; want the failed run's log", got, err)
		}
	})

	t.Run("GH-9_gh_failures_are_errors", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(listArgv, testutil.Reply{Stdout: runs})
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if _, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("FailedLog = %v; want ErrNetwork", err)
		}
	})
}

var _ forge.FailLogs = (*github.Client)(nil)

func TestRuns(t *testing.T) {
	argv := []string{"gh", verbRun, verbList, flagRepo, repo, flagCommit, headSHA, flagLimit, "20", flagJSON, "status,updatedAt,conclusion,databaseId"}
	t.Run("GH-29_a_queued_run_is_active_and_the_newest_update_counts", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[{"status":"completed","updatedAt":"2026-11-25T10:05:00Z"},` +
			`{"status":"queued","updatedAt":"2026-11-25T10:00:00Z"}]`})
		got, err := c.Runs(context.Background(), repo, headSHA)
		want := forge.RunState{Active: true, LastActivity: start.Add(5 * time.Minute)}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Fatalf("Runs (-want +got):\n%s err %v", diff, err)
		}
	})
	t.Run("GH-56_completed_runs_that_ended_in_startup_failure_are_named", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[{"status":"completed","conclusion":"startup_failure","databaseId":7,` +
			`"updatedAt":"2026-11-25T10:00:00Z"},{"status":"completed","conclusion":"failure","databaseId":8,` +
			`"updatedAt":"2026-11-25T10:00:00Z"}]`})
		got, err := c.Runs(context.Background(), repo, headSHA)
		want := forge.RunState{LastActivity: start, StartupFailed: []int64{7}, Failed: []int64{8}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Fatalf("Runs (-want +got):\n%s err %v", diff, err)
		}
	})
	t.Run("TR-3_completed_runs_that_failed_are_named_for_the_flaky_rerun", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[{"status":"completed","conclusion":"failure","databaseId":8,` +
			`"updatedAt":"2026-11-25T10:00:00Z"},{"status":"completed","conclusion":"success","databaseId":9,` +
			`"updatedAt":"2026-11-25T10:00:00Z"}]`})
		got, err := c.Runs(context.Background(), repo, headSHA)
		want := forge.RunState{LastActivity: start, Failed: []int64{8}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Fatalf("Runs (-want +got):\n%s err %v", diff, err)
		}
	})
	t.Run("GH-29_only_completed_runs_are_not_active", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[{"status":"completed","updatedAt":"2026-11-25T10:00:00Z"}]`})
		got, err := c.Runs(context.Background(), repo, headSHA)
		if err != nil || got.Active {
			t.Fatalf("Runs = %+v, %v; want not active", got, err)
		}
	})
	for _, tc := range []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"GH-29_network_failure", testutil.Reply{ExitCode: 1, Stderr: netStderr}, forge.ErrNetwork},
		{"GH-29_unreadable_answer", testutil.Reply{Stdout: notJSON}, forge.ErrUnreadable},
		{"GH-29_run_without_status", testutil.Reply{Stdout: `[{"updatedAt":"2026-11-25T10:00:00Z"}]`}, forge.ErrUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, tc.reply)
			if _, err := c.Runs(context.Background(), repo, headSHA); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
		})
	}
}

func TestRerun(t *testing.T) {
	argv := []string{"gh", verbRun, "rerun", "4711", flagRepo, repo}
	t.Run("GH-56_a_startup_failure_run_is_rerun_whole", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{})
		if err := c.Rerun(context.Background(), repo, runID); err != nil {
			t.Fatalf("Rerun: %v", err)
		}
	})
	t.Run("GH-56_a_failed_rerun_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if err := c.Rerun(context.Background(), repo, runID); !errors.Is(err, forge.ErrNetwork) {
			t.Fatalf("Rerun err = %v; want forge.ErrNetwork", err)
		}
	})
}

// see SCENARIOS GH-121
func TestHeadRuns(t *testing.T) {
	argv := []string{"gh", verbRun, verbList, flagRepo, repo, flagCommit, headSHA, flagLimit, "100", flagJSON,
		"databaseId,attempt,event,headBranch,status,conclusion"}
	t.Run("GH-121_every_run_is_named_with_its_event_and_end", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[{"databaseId":7,"attempt":1,"event":"pull_request","headBranch":"feat/x","status":"queued","conclusion":""},` +
			`{"databaseId":8,"attempt":2,"event":"push","headBranch":"main","status":"completed","conclusion":"cancelled"},` +
			`{"databaseId":9,"attempt":1,"event":"pull_request","headBranch":"feat/x","status":"completed","conclusion":"failure"}]`})
		got, err := c.HeadRuns(context.Background(), repo, headSHA)
		want := []forge.WorkflowRun{{ID: 7, Attempt: 1, Event: forge.EventPullRequest, Branch: "feat/x"},
			{ID: 8, Attempt: 2, Event: "push", Branch: "main", Done: true, Cancelled: true},
			{ID: 9, Attempt: 1, Event: forge.EventPullRequest, Branch: "feat/x", Done: true, Failed: true}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("HeadRuns err %v (-want +got):\n%s", err, diff)
		}
	})
	full := strings.Repeat(`{"databaseId":7,"attempt":1,"event":"push","status":"queued"},`, 100)
	for _, tc := range []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"GH-121_a_list_the_forge_fails_is_an_error", testutil.Reply{ExitCode: 1, Stderr: netStderr}, forge.ErrNetwork},
		{"GH-121_an_unreadable_list_is_an_error", testutil.Reply{Stdout: notJSON}, forge.ErrUnreadable},
		{"GH-121_a_run_without_an_event_is_an_error", testutil.Reply{Stdout: `[{"databaseId":7,"attempt":1,"status":"queued"}]`},
			forge.ErrUnreadable},
		{"GH-124_an_ended_run_without_a_conclusion_is_an_error", testutil.Reply{
			Stdout: `[{"databaseId":7,"attempt":1,"event":"push","status":"completed"}]`}, forge.ErrUnreadable},
		{"GH-124_a_run_without_an_attempt_is_an_error", testutil.Reply{Stdout: `[{"databaseId":7,"event":"push","status":"queued"}]`},
			forge.ErrUnreadable},
		{"GH-121_a_full_page_is_an_error", testutil.Reply{Stdout: "[" + strings.TrimSuffix(full, ",") + "]"},
			forge.ErrUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, tc.reply)
			if got, err := c.HeadRuns(context.Background(), repo, headSHA); !errors.Is(err, tc.want) {
				t.Errorf("HeadRuns = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// see SCENARIOS GH-121
func TestCancelRun(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reply    testutil.Reply
		accepted bool
		want     error
	}{
		{"GH-121_a_run_is_cancelled", testutil.Reply{}, true, nil},
		{"GH-124_a_run_that_has_ended_is_no_error_and_no_accepted_cancel", testutil.Reply{ExitCode: 1,
			Stderr: "Cannot cancel a workflow run that is completed"}, false, nil},
		{"GH-121_a_cancel_the_network_fails_is_an_error", testutil.Reply{ExitCode: 1, Stderr: netStderr}, false,
			forge.ErrNetwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect([]string{"gh", verbRun, "cancel", "4711", flagRepo, repo}, tc.reply)
			if got, err := c.CancelRun(context.Background(), repo, runID); got != tc.accepted || !errors.Is(err, tc.want) {
				t.Errorf("CancelRun = %v, %v; want %v, %v", got, err, tc.accepted, tc.want)
			}
		})
	}
}

// see SCENARIOS GH-123
func TestRunEnd(t *testing.T) {
	job := func(conclusion, start, end string) string {
		return fmt.Sprintf(`{"name":"j","conclusion":%q,"startedAt":"2026-07-01T10:%s:00Z","completedAt":"2026-07-01T10:%s:00Z"}`,
			conclusion, start, end)
	}
	ran := func(conclusion string, js ...string) testutil.Reply {
		return testutil.Reply{Stdout: fmt.Sprintf(`{"attempt":2,"conclusion":%q,"updatedAt":"2026-07-01T10:08:00Z","jobs":[%s]}`, conclusion,
			strings.Join(js, ","))}
	}
	ended := time.Date(2026, 7, 1, 10, 8, 0, 0, time.UTC)
	stop := time.Date(2026, 7, 1, 10, 4, 0, 0, time.UTC)
	byNeeds := []string{job("success", "00", "01"), job("cancelled", "00", "05"), job("cancelled", "00", "06"),
		job("failure", "06", "07")}
	byItself := []string{job("failure", "00", "04"), job("cancelled", "00", "05"), job("failure", "05", "06")}
	for _, tc := range []struct {
		name  string
		reply testutil.Reply
		cut   bool
		// cancelled says the run or one of its jobs ended cancelled.
		cancelled bool
		end       time.Time
		err       error
	}{
		{"GH-123_a_job_that_failed_because_its_needs_were_cancelled", ran("failure", byNeeds...), true, true, ended, nil},
		{"GH-123_a_cancelled_run_with_such_a_job", ran("cancelled", byNeeds...), true, true, ended, nil},
		{"GH-123_a_job_that_failed_first_and_cancelled_its_siblings", ran("failure", byItself...), false, true, ended, nil},
		{"GH-123_a_cancelled_run_with_a_job_that_failed_by_itself", ran("cancelled", byItself...), false, true, ended, nil},
		{"GH-123_a_cancelled_run_whose_only_job_result_is_a_failure", ran("cancelled", job("failure", "00", "04")),
			false, true, ended, nil},
		{"GH-123_a_cancelled_run_without_a_failed_job", ran("cancelled", job("success", "00", "01"),
			job("skipped", "05", "05")), true, true, ended, nil},
		{"GH-123_a_cancelled_run_that_never_had_a_job", ran("cancelled"), true, true, ended, nil},
		{"GH-123_a_job_with_an_unknown_conclusion_counts_as_failed", ran("cancelled", job("new_word", "00", "05"),
			job("cancelled", "00", "05")), false, true, ended, nil},
		{"GH-123_a_job_that_did_not_start_beside_a_cancelled_one", ran("failure", job("startup_failure", "00", "05"),
			job("cancelled", "00", "05")), false, true, ended, nil},
		{"GH-124_a_job_cancelled_before_the_stop", ran("cancelled", job("cancelled", "00", "03"), job("cancelled", "00", "05")),
			false, true, ended, nil},
		{"GH-124_a_job_cancelled_at_the_time_of_the_stop", ran("cancelled", job("cancelled", "00", "04")), false, true, ended, nil},
		{"GH-124_a_cancelled_run_whose_cancelled_job_has_no_end", ran("cancelled", `{"name":"j","conclusion":"cancelled"}`),
			false, true, ended, nil},
		{"GH-124_a_job_that_failed_after_another_one_timed_out_before_the_stop", ran("cancelled", job("cancelled", "00", "02"),
			job("failure", "03", "05"), job("cancelled", "00", "05")), false, true, ended, nil},
		{"GH-124_a_job_that_started_as_the_cancelled_one_ended", ran("failure", job("cancelled", "00", "05"),
			job("failure", "05", "06")), false, true, ended, nil},
		{"GH-123_a_failure_without_a_cancelled_job", ran("failure", job("failure", "00", "04")), false, false, ended, nil},
		{"GH-123_a_failed_run_without_a_failed_or_cancelled_job", ran("failure"), false, false, ended, nil},
		{"GH-123_a_cancelled_job_without_an_end", ran("failure", `{"name":"j","conclusion":"cancelled"}`,
			job("failure", "05", "06")), false, true, ended, nil},
		{"GH-123_a_job_that_ends_after_the_run_was_updated_moves_the_end", ran("cancelled", job("cancelled", "00", "09")),
			true, true, ended.Add(time.Minute), nil},
		{"GH-124_a_later_attempt_than_the_stopped_one", testutil.Reply{Stdout: `{"attempt":3,"conclusion":"cancelled",` +
			`"updatedAt":"2026-07-01T10:08:00Z","jobs":[]}`}, false, true, ended, nil},
		{"GH-124_an_unknown_attempt", testutil.Reply{Stdout: `{"conclusion":"cancelled","updatedAt":"2026-07-01T10:08:00Z","jobs":[]}`},
			false, true, ended, nil},
		{"GH-123_a_run_without_an_end_is_unreadable", testutil.Reply{Stdout: `{"conclusion":"cancelled","jobs":[]}`}, false, false,
			time.Time{}, forge.ErrUnreadable},
		{"GH-123_unreadable_jobs", testutil.Reply{Stdout: notJSON}, false, false, time.Time{}, forge.ErrUnreadable},
		{"GH-123_a_read_the_network_fails", testutil.Reply{ExitCode: 1, Stderr: netStderr}, false, false, time.Time{},
			forge.ErrNetwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect([]string{"gh", verbRun, verbView, "4711", flagRepo, repo, flagJSON, "attempt,conclusion,updatedAt,jobs"}, tc.reply)
			got, err := c.RunEnd(context.Background(), repo, forge.RunAttempt{ID: runID, Attempt: 2}, stop)
			want := forge.RunEnd{Cut: tc.cut, Cancelled: tc.cancelled, Ended: tc.end}
			if diff := cmp.Diff(want, got); !errors.Is(err, tc.err) || diff != "" {
				t.Errorf("RunEnd err %v, want %v (-want +got):\n%s", err, tc.err, diff)
			}
		})
	}
}
