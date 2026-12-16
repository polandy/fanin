package github_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var (
	pendingListArgv = []string{"gh", verbRun, verbList, flagRepo, repo, flagCommit, headSHA, flagLimit, "20", flagJSON,
		"databaseId,conclusion"}
	jobsArgv   = []string{"gh", api, "repos/acme/widget/actions/runs/3/jobs?per_page=100"}
	jobLogArgv = []string{"gh", api, "--allow-escape-sequences", "repos/acme/widget/actions/jobs/77/logs"}
)

// pendingRuns is a run still in progress next to a successful one.
const pendingRuns = `[{"databaseId":3,"conclusion":""},{"databaseId":1,"conclusion":"success"}]`

// failedJobs is run 3: TypeScript completed and failed in "Run tests" while e2e still runs.
const failedJobs = `{"jobs":[
 {"id":77,"name":"TypeScript","status":"completed","conclusion":"failure","steps":[
  {"name":"Set up job","status":"completed","conclusion":"success","started_at":"2026-12-13T10:00:00Z","completed_at":"2026-12-13T10:00:01Z"},
  {"name":"Run tests","status":"completed","conclusion":"failure","started_at":"2026-12-13T10:00:02Z","completed_at":"2026-12-13T10:00:05Z"},
  {"name":"Post checkout","status":"completed","conclusion":"success","started_at":"2026-12-13T10:00:06Z","completed_at":"2026-12-13T10:00:06Z"}]},
 {"id":78,"name":"e2e (1/4)","status":"in_progress","conclusion":null,"steps":[]}]}`

// jobLog is the raw log of job 77, byte order mark first, one line per step.
const jobLog = "\ufeff2026-12-13T10:00:00.5000000Z setting up\n" +
	"2026-12-13T10:00:02.1000000Z \x1b[32m Tests \x1b[39m 140 passed (140)\n" +
	"2026-12-13T10:00:04.9000000Z ERROR: Coverage for branches (50%) does not meet \"src/a.ts\" threshold (75%)\n" +
	"2026-12-13T10:00:05.2000000Z ##[error]Process completed with exit code 1.\n" +
	"2026-12-13T10:00:06.3000000Z cleaning up " + token + "\n"

// see SCENARIOS GH-76
func TestFailedLogOfARunInProgress(t *testing.T) {
	t.Run("GH-76_a_failed_job_of_a_run_in_progress_gives_its_failed_step", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(pendingListArgv, testutil.Reply{Stdout: pendingRuns})
		r.Expect(jobsArgv, testutil.Reply{Stdout: failedJobs})
		r.Expect(jobLogArgv, testutil.Reply{Stdout: jobLog})
		got, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if err != nil {
			t.Fatalf("FailedLog: %v", err)
		}
		want := "TypeScript\tRun tests\t2026-12-13T10:00:02.1000000Z \x1b[32m Tests \x1b[39m 140 passed (140)\n" +
			"TypeScript\tRun tests\t2026-12-13T10:00:04.9000000Z ERROR: Coverage for branches (50%) does not meet \"src/a.ts\" threshold (75%)\n" +
			"TypeScript\tRun tests\t2026-12-13T10:00:05.2000000Z ##[error]Process completed with exit code 1.\n"
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("FailedLog (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-76_a_job_without_a_failed_step_gives_its_whole_log_redacted", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(pendingListArgv, testutil.Reply{Stdout: pendingRuns})
		r.Expect(jobsArgv, testutil.Reply{Stdout: `{"jobs":[{"id":77,"name":"TypeScript","status":"completed",` +
			`"conclusion":"timed_out","steps":[]}]}`})
		r.Expect(jobLogArgv, testutil.Reply{Stdout: jobLog})
		got, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if err != nil {
			t.Fatalf("FailedLog: %v", err)
		}
		want := "TypeScript\t\t2026-12-13T10:00:00.5000000Z setting up\n"
		if !strings.HasPrefix(got, want) {
			t.Errorf("FailedLog = %q, want it to start with %q", got, want)
		}
		if !strings.Contains(got, forge.Redacted) || strings.Contains(got, token) {
			t.Errorf("FailedLog = %q, want the token redacted", got)
		}
	})

	t.Run("GH-76_a_run_in_progress_without_a_failed_job_is_pending", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(pendingListArgv, testutil.Reply{Stdout: pendingRuns})
		r.Expect(jobsArgv, testutil.Reply{Stdout: `{"jobs":[{"id":78,"name":"e2e","status":"in_progress","conclusion":null}]}`})
		if _, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax); !errors.Is(err, forge.ErrRunPending) {
			t.Errorf("FailedLog = %v; want ErrRunPending", err)
		}
	})

	t.Run("GH-76_a_log_endpoint_that_answers_an_error_is_an_error_not_pending", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(pendingListArgv, testutil.Reply{Stdout: pendingRuns})
		r.Expect(jobsArgv, testutil.Reply{Stdout: failedJobs})
		r.Expect(jobLogArgv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		_, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if !errors.Is(err, forge.ErrNetwork) || errors.Is(err, forge.ErrRunPending) {
			t.Errorf("FailedLog = %v; want ErrNetwork and not ErrRunPending", err)
		}
	})

	t.Run("GH-76_an_unreadable_jobs_answer_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(pendingListArgv, testutil.Reply{Stdout: pendingRuns})
		r.Expect(jobsArgv, testutil.Reply{Stdout: notJSON})
		if _, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("FailedLog = %v; want ErrUnreadable", err)
		}
	})
}

// see SCENARIOS TR-8
func TestFailedLogReadsTheFailingAssertionWhileRunsPending(t *testing.T) {
	t.Run("TR-8_the_job_log_not_the_run_level_log_names_the_expect_failure", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(pendingListArgv, testutil.Reply{Stdout: pendingRuns})
		r.Expect(jobsArgv, testutil.Reply{Stdout: failedJobs})
		r.Expect(jobLogArgv, testutil.Reply{Stdout: "2026-12-13T10:00:02.1000000Z Fontconfig error: no cache\n" +
			"2026-12-13T10:00:03.1000000Z   1) [chromium] › tests/e2e/a.spec.ts:43:5 › board › shows ──\n" +
			"2026-12-13T10:00:03.2000000Z     Error: expect(locator).toBeVisible()\n"})
		got, err := c.FailedLog(context.Background(), repo, headSHA, forge.FailLogMax)
		if err != nil {
			t.Fatalf("FailedLog: %v", err)
		}
		d := digest.Parse(got)
		if len(d.Jobs) != 1 || d.Jobs[0].FirstError != "Error: expect(locator).toBeVisible()" {
			t.Errorf("digest = %+v, want the expect() failure as first error", d.Jobs)
		}
	})
}
