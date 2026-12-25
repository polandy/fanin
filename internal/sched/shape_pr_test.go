package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const reviewNote = "rename the flag"

var donePR = model.Result{Kind: model.ResultDonePR, PR: prNumber}

func conflictPR() forge.PR {
	pr := greenPR()
	pr.Mergeable = forge.MergeableConflicted
	return pr
}

// reviewRedPR has green CI and a review that is not ready.
func reviewRedPR() forge.PR {
	pr := greenPR()
	pr.Checks[1].State, pr.Checks[1].Description = forge.CheckFailure, reviewNote
	return pr
}

// headed is pr at the head commit sha.
func headed(pr forge.PR, sha string) forge.PR {
	pr.HeadSHA = sha
	return pr
}

// reviewRound answers a review red on a new head and runs redRound.
func (r *mergeRig) reviewRound(run model.Run, n int) string {
	r.t.Helper()
	r.f.answer(headed(reviewRedPR(), fmt.Sprintf("head%d", n)))
	return r.redRound(run, n)
}

// noChecksPR is a Gitea PR without any status.
func noChecksPR() forge.PR {
	pr := greenPR()
	pr.Checks = nil
	return pr
}

// prRig is a merge rig whose forge answers prs in turn.
func prRig(t *testing.T, cfg config.Config, prs ...forge.PR) *mergeRig {
	t.Helper()
	r := newMergeRig(t, cfg)
	if len(prs) > 0 {
		r.f.prs = prs
	}
	return r
}

// startPR adds a PR owner task of kind (the project's when empty) and waits until its first run works.
func (r *mergeRig) startPR(id model.TaskID, kind string) model.Run {
	r.t.Helper()
	task := ownerTask(id)
	task.WorkerKind = kind
	r.addTask(task)
	r.until(r.runIn(RunID(id, 1), model.RunWorking))
	return r.run(RunID(id, 1))
}

// nudgedWith waits until the run's n-th nudge is sent and returns its text.
func (r *mergeRig) nudgedWith(run model.Run, n int) string {
	r.t.Helper()
	r.until(func() bool { return len(r.rt.sent(run.Worker.Agent)) >= n })
	return r.rt.sent(run.Worker.Agent)[n-1]
}

// reportEdited edits the PR body and reports the PR, so the gate reads it also on an unmoved head.
func (r *mergeRig) reportEdited(run model.Run) {
	r.t.Helper()
	r.f.editBody()
	r.report(run, donePR)
}

// redRound edits the PR body, reports the PR and waits for the n-th nudge, which sends the run back to work.
func (r *mergeRig) redRound(run model.Run, n int) string {
	r.t.Helper()
	r.reportEdited(run)
	return r.backAtWork(run, n)
}

// unmovedRound reports the unchanged PR and waits for the n-th nudge, which sends the run back to work.
func (r *mergeRig) unmovedRound(run model.Run, n int) string {
	r.t.Helper()
	r.report(run, donePR)
	return r.backAtWork(run, n)
}

// backAtWork waits for the n-th nudge of run and for run and its task to work again.
func (r *mergeRig) backAtWork(run model.Run, n int) string {
	r.t.Helper()
	text := r.nudgedWith(run, n)
	r.until(r.runIn(run.ID, model.RunWorking))
	r.until(r.taskIn(run.TaskID, model.TaskRunning))
	return text
}

func (r *mergeRig) noMerge() {
	r.t.Helper()
	r.quiet()
	if got := r.log.all(); len(got) != 0 {
		r.t.Errorf("merges = %v, want none", got)
	}
}

func TestPRGreen(t *testing.T) {
	parallel(t)
	t.Run("GH-13_a_green_GitHub_PR_merges_without_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		v := r.events("a1", model.EventGateVerdict)
		if len(v) != 1 || v[0] != GreenDetail+"#42: GREEN "+prTitle+" ("+AutoNote+")" {
			t.Errorf("verdicts = %q, want one auto green", v)
		}
		if got := r.run(run.ID).Branch; got != headBranch {
			t.Errorf("run branch = %q, want the PR head %q", got, headBranch)
		}
		r.until(r.stopped(run.Worker.Agent))
	})

	t.Run("GH-8_a_worker_that_ends_after_its_review_waits_for_CI_and_merges_without_a_nudge", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: "review posted"})
		r.quiet()
		r.advance(30 * time.Minute)
		r.until(r.taskIn("a1", model.TaskDone))
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-7_checks_that_turn_green_merge_after_one_watch_interval_not_the_watch_timeout", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		r.quiet()
		if due := r.timers("a1")[gate.TimerWait].Sub(r.clk.Now()); due > gate.WatchInterval {
			t.Fatalf("gate_wait due in %s, want the next read within %s", due, gate.WatchInterval)
		}
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	// see SCENARIOS OC-7
	ocMerge := []struct {
		name, merge string
		merged      bool
	}{
		{"OC-7_an_opencode_green_PR_merges_with_oc_merge_auto", config.OCMergeAuto, true},
		{"OC-7_an_opencode_green_PR_waits_for_the_go_with_oc_merge_manual", config.OCMergeManual, false},
	}
	for _, tc := range ocMerge {
		t.Run(tc.name, func(t *testing.T) {
			cfg := mergeConfig()
			cfg.Projects[0].OCMerge = tc.merge
			r := prRig(t, cfg)
			r.start()
			run := r.startPR("a1", kindOC)
			r.report(run, donePR)
			r.until(r.hasEvent("a1", model.EventGateVerdict))
			v := r.events("a1", model.EventGateVerdict)[0]
			if !tc.merged {
				if v != ReadyDetail+"#42: GREEN "+prTitle+"; "+OCManualNote {
					t.Errorf("verdict = %q, want ready with %q", v, OCManualNote)
				}
				r.noMerge()
				r.goMerge("a1")
			} else if v != GreenDetail+"#42: GREEN "+prTitle+" ("+OCAutoNote+")" {
				t.Errorf("verdict = %q, want an opencode auto green", v)
			}
			r.until(r.taskIn("a1", model.TaskDone))
			if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
				t.Errorf("merges (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("GT-7_a_Gitea_green_docs_PR_merges_under_the_lock_and_hook_as_docs-only_auto", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.f.files = []string{docFile}
		r.gates = &fakeGates{forge: r.f, kind: forge.KindGitea}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if v := r.events("a1", model.EventGateVerdict); len(v) != 1 ||
			v[0] != GreenDetail+"#42: GREEN docs "+prTitle+" ("+DocsAutoNote+")" {
			t.Errorf("verdicts = %q, want one docs-only auto green", v)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	ready := []struct {
		name string
		prs  []forge.PR
		want string
	}{
		{"GT-8_OA-6_a_Gitea_green_code_PR_is_ready_and_the_owner_go_merges_it", []forge.PR{greenPR()},
			ReadyDetail + "#42: GREEN code " + prTitle + "; " + GateCodeNote},
		{"GT-8_OA-6_MG-20_a_Gitea_PR_without_CI_is_ready_and_the_owner_go_merges_its_head", []forge.PR{noChecksPR()},
			ReadyDetail + "#42: NOCI: no checks after 1 polls; " + NoCINote},
	}
	for _, tc := range ready {
		t.Run(tc.name, func(t *testing.T) {
			cfg := mergeConfig()
			cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute),
				NociAfterPolls: 1, MaxPolls: 2}
			r := prRig(t, cfg, tc.prs...)
			r.f.files = []string{codeFile}
			r.gates = &fakeGates{forge: r.f, kind: forge.KindGitea}
			r.m.greenHeads = func(int) []string { return []string{greenPR().HeadSHA} } // NOCI: the re-gate's head
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			for !r.hasEvent("a1", model.EventGateVerdict)() {
				r.until(func() bool {
					_, ok := r.timers("a1")[gate.TimerPoll]
					return ok || r.hasEvent("a1", model.EventGateVerdict)()
				})
				r.advance(time.Minute)
			}
			if v := r.events("a1", model.EventGateVerdict); v[0] != tc.want {
				t.Errorf("verdict = %q, want %q", v[0], tc.want)
			}
			r.noMerge()
			r.goMerge("a1")
			r.until(r.taskIn("a1", model.TaskDone))
			if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
				t.Errorf("merges (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{greenPR().HeadSHA}, r.m.boundHeads()); diff != "" {
				t.Errorf("bound heads (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPRPushed(t *testing.T) {
	parallel(t)
	pushed := model.Result{Kind: model.ResultPushed, Branch: headBranch}

	t.Run("GH-16_a_pushed_report_is_nudged_once_and_a_following_done_pr_gates", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, pushed)
		text := r.nudgedWith(run, 1)
		want, err := prompt.Render(prompt.NudgePushed, prompt.Vars{Repo: pathAlpha, Base: baseMain, Hint: headBranch})
		if err != nil {
			t.Fatal(err)
		}
		if text != want {
			t.Errorf("nudge = %q, want %q", text, want)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		timers := r.timers("a1")
		if _, ok := timers[TimerStall]; !ok {
			t.Errorf("timers = %v, want the stall timer armed", timers)
		}
		if _, ok := timers[TimerTimeout]; !ok {
			t.Errorf("timers = %v, want the timeout armed", timers)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.events("a1", model.EventWorkerNudged); !slices.Equal(got, []string{string(prompt.NudgePushed)}) {
			t.Errorf("worker_nudged = %q, want one %s", got, prompt.NudgePushed)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none: the owner was never asked", n)
		}
	})

	t.Run("GH-19_a_pushed_report_after_the_secure_nudge_keeps_the_PR_task_live", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		r.up.commits = []string{"fed789 wire the nudge"}
		run := r.startPR("a1", "")
		r.report(run, pushed)
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.send(run.Worker.Agent, idle())
		r.nudgedWith(run, 2)
		r.send(run.Worker.Agent, idle())
		if got, want := r.nudgedWith(run, 3), nudgeText(t, prompt.NudgeSecurePR); got != want {
			t.Fatalf("secure nudge = %q, want the PR wording %q", got, want)
		}
		r.report(run, pushed)
		got, want := r.nudgedWith(run, 4), nudgeText(t, prompt.NudgeSecured)
		if got != want {
			t.Errorf("nudge after the pushed report = %q, want %q", got, want)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
		timers := r.timers("a1")
		if _, ok := timers[TimerStall]; !ok {
			t.Errorf("timers = %v, want the stall timer armed", timers)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("GH-16_a_second_pushed_report_asks_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, pushed)
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.report(run, pushed)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail+run.Worker.Agent+": ") ||
			!strings.Contains(got, "reported pushed without a PR") {
			t.Errorf("task detail = %q, want blocked as pushed without a PR", got)
		}
		r.checkStuck(r.stuckQuestion("a1"), []string{owner.StuckResume, owner.StuckMarkDone, owner.StuckCancel},
			"reported pushed without a PR")
		if got := r.rt.sent(run.Worker.Agent); len(got) != 1 {
			t.Errorf("prompts = %d, want the one nudge", len(got))
		}
		r.noMerge()
	})
}

// untilHeadRetry waits until the retry timer after the n-th failed head read is armed: its due time is the
// sum of the n doubling retry intervals after the epoch, durable state that no later read or fire can pass unseen. The read count
// is checked once the timer shows it.
func (r *mergeRig) untilHeadRetry(n int) {
	r.t.Helper()
	due := epoch.Add(time.Duration(1<<n-1) * gate.RetryInterval)
	r.until(func() bool { return r.timers("a1")[TimerHeadRetry].Equal(due) })
	if got := r.f.prReads(); got != n {
		r.t.Fatalf("PR reads = %d with the retry timer of read %d armed, want %d", got, n, n)
	}
}

func TestPRHead(t *testing.T) {
	parallel(t)
	onBase := greenPR()
	onBase.HeadBranch = baseMain
	cases := []struct {
		name  string
		pr    forge.PR
		setup func(r *mergeRig, run model.Run)
		res   model.Result
		want  string
	}{
		{name: "GH-14_a_PR_that_heads_the_base_branch_is_blocked", pr: onBase, res: donePR,
			want: "#42 heads the base branch main"},
		{name: "GH-14_a_PR_another_run_claims_is_blocked", pr: greenPR(), res: donePR,
			setup: func(r *mergeRig, _ model.Run) {
				other := r.startPR("b1", "")
				r.tx(func(ctx context.Context, tx *store.Tx) error {
					return tx.SetRunBranch(ctx, other.ID, headBranch)
				})
			},
			want: "#42 is claimed by task b1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig(), tc.pr)
			r.start()
			run := r.startPR("a1", "")
			if tc.setup != nil {
				tc.setup(r, run)
			}
			r.report(run, tc.res)
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			got := r.lastDetail("a1")
			if !strings.HasPrefix(got, BlockedDetail+run.Worker.Agent+": ") || !strings.Contains(got, tc.want) {
				t.Errorf("task detail = %q, want blocked with %q", got, tc.want)
			}
			if v := r.events("a1", model.EventGateVerdict); len(v) != 0 {
				t.Errorf("verdicts = %q, want none: never gated", v)
			}
			r.noMerge()
		})
	}

	t.Run("GH-28_a_transient_head_read_is_read_again_without_a_question", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.f.prs, r.f.errs = []forge.PR{greenPR(), greenPR()}, []error{forge.ErrNetwork}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.untilHeadRetry(1)
		r.advance(gate.RetryInterval)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task state = %s, want no question after a transient read", got)
		}
		r.quiet()
	})

	t.Run("GH-28_a_head_read_that_stays_transient_asks_the_owner_with_the_last_error", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.f.prs, r.f.errs = nil, []error{forge.ErrNetwork}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		for n := 1; n < gate.MaxReadErrors; n++ {
			r.untilHeadRetry(n)
			r.advance(gate.RetryInterval << (n - 1))
		}
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.f.prReads(); got != gate.MaxReadErrors {
			t.Errorf("PR reads = %d, want %d", got, gate.MaxReadErrors)
		}
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, GateErrorDetail+"#42: ") ||
			!strings.Contains(got, forge.ErrNetwork.Error()) {
			t.Errorf("task detail = %q, want %s#42 with the cause", got, GateErrorDetail)
		}
		if v := r.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdicts = %q, want none", v)
		}
		r.noMerge()
	})

	t.Run("GH-28_a_permanent_head_read_error_asks_the_owner_at_once", func(t *testing.T) {
		for _, cause := range []error{forge.ErrAuth, forge.ErrNotFound} {
			t.Run(cause.Error(), func(t *testing.T) {
				r := prRig(t, mergeConfig())
				r.f.prs, r.f.errs = nil, []error{cause}
				r.start()
				run := r.startPR("a1", "")
				r.report(run, donePR)
				r.until(r.taskIn("a1", model.TaskNeedsOwner))
				if got := r.f.prReads(); got != 1 {
					t.Errorf("PR reads = %d, want 1", got)
				}
				if got := r.lastDetail("a1"); !strings.HasPrefix(got, GateErrorDetail+"#42: ") ||
					!strings.Contains(got, cause.Error()) {
					t.Errorf("task detail = %q, want %s#42 with the cause", got, GateErrorDetail)
				}
				r.noMerge()
			})
		}
	})

	t.Run("FP-6_a_gate_without_a_reader_is_a_named_error", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.gates = &fakeGates{err: errNoForge}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, GateErrorDetail+"#42: ") ||
			!strings.Contains(got, errNoForge.Error()) {
			t.Errorf("task detail = %q, want %s#42 with the cause", got, GateErrorDetail)
		}
		r.noMerge()
	})
}

// fakeFailLog answers every read with log or err and records the PR numbers it was asked for.
type fakeFailLog struct {
	mu   sync.Mutex
	log  string
	byPR map[int]string // the log of a PR, in place of log
	err  error
	asks []int
}

func (f *fakeFailLog) FailedLog(_ context.Context, _ config.Project, pr int) (string, error) {
	offLoop("FailLog.FailedLog")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, pr)
	if l, ok := f.byPR[pr]; ok {
		return l, f.err
	}
	return f.log, f.err
}

// fakeReviewText answers every read with text or err.
type fakeReviewText struct {
	text string
	err  error
}

func (f *fakeReviewText) ReviewText(context.Context, config.Project, int) (string, error) {
	offLoop("ReviewText.ReviewText")
	return f.text, f.err
}

func TestPRRedReviewText(t *testing.T) {
	parallel(t)
	const body = "## PR quality review - internal/x.go:3 lacks a test."
	t.Run("GH-10_the_review_nudge_carries_the_review_text_without_a_doubled_not_ready", func(t *testing.T) {
		r := prRig(t, mergeConfig(), reviewRedPR())
		r.reviewText = &fakeReviewText{text: body}
		r.start()
		text := r.redRound(r.startPR("a1", ""), 1)
		if !strings.Contains(text, body) || strings.Contains(text, "not ready") {
			t.Errorf("review nudge = %q, want the review text and no doubled not ready", text)
		}
	})

	t.Run("GH-10_an_unreadable_review_nudges_with_the_gate_reasons", func(t *testing.T) {
		r := prRig(t, mergeConfig(), reviewRedPR())
		r.reviewText = &fakeReviewText{err: errors.New("gh down")}
		r.start()
		text := r.redRound(r.startPR("a1", ""), 1)
		if !strings.Contains(text, "review: not ready: "+reviewNote) || strings.Contains(text, "gh down") {
			t.Errorf("review nudge = %q, want the gate reasons without the read error", text)
		}
	})
}

func TestPRReviewNudgeOnce(t *testing.T) {
	parallel(t)
	// see SCENARIOS GH-10
	t.Run("GH-10_a_review_already_nudged_on_the_same_head_is_not_sent_again_nor_counted", func(t *testing.T) {
		r := prRig(t, mergeConfig(), headed(reviewRedPR(), "head1"))
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerPoll]; return ok })
		if got := len(r.rt.sent(run.Worker.Agent)); got != 1 {
			t.Errorf("nudges sent = %d, want the one", got)
		}
		if got := r.run(run.ID).Budget.ReviewNudges; got != 1 {
			t.Errorf("review nudges counted = %d, want 1", got)
		}
		r.f.answer(headed(reviewRedPR(), headSecond))
		r.advance(ReviewRepoll)
		r.nudgedWith(run, 2)
		if got := r.run(run.ID).Budget.ReviewNudges; got != 2 {
			t.Errorf("review nudges counted = %d, want 2", got)
		}
	})

	t.Run("GH-10_a_review_that_never_changes_pauses_after_the_repolls", func(t *testing.T) {
		r := prRig(t, mergeConfig(), headed(reviewRedPR(), "head1"))
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.report(run, donePR)
		for i := 0; i < ReviewRepolls && !r.taskIn("a1", model.TaskPaused)(); i++ {
			r.until(func() bool { _, ok := r.timers("a1")[gate.TimerPoll]; return ok })
			r.advance(ReviewRepoll)
		}
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := len(r.rt.sent(run.Worker.Agent)); got != 1 {
			t.Errorf("nudges sent = %d, want the one", got)
		}
	})
}

func TestPRPausedReviewBlockers(t *testing.T) {
	parallel(t)
	long := "## PR quality review\n### Blockers\n" + strings.Repeat("blocker ", 400) + "\n\nMerge readiness: Not ready"
	for _, tc := range []struct {
		name string
		rt   ReviewTexts
		want func(detail string) bool
	}{
		{"the_open_blockers_are_listed", &fakeReviewText{text: "## PR quality review\n### Findings\n- f\n### Blockers\n- BLOCKER-X\n\nMerge readiness: Not ready"},
			func(d string) bool { return strings.HasSuffix(d, "open blockers: BLOCKER-X") }},
		{"a_long_blockers_section_is_cut", &fakeReviewText{text: long},
			func(d string) bool {
				return len([]rune(d)) < 2*review.TextLimit && strings.Contains(d, "open blockers: blocker")
			}},
		{"an_unreadable_review_still_pauses_without_blockers", &fakeReviewText{err: errors.New("gh down")},
			func(d string) bool { return !strings.Contains(d, "open blockers") && !strings.Contains(d, "gh down") }},
		{"no_review_text_source_still_pauses", nil,
			func(d string) bool { return !strings.Contains(d, "open blockers") }},
	} {
		t.Run("GH-10_pause_for_spent_review_nudges_"+tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig(), reviewRedPR())
			if tc.rt != nil {
				r.reviewText = tc.rt
			}
			r.start()
			run := r.startPR("a1", "")
			for i := 1; i <= ReviewNudges; i++ {
				r.reviewRound(run, i)
			}
			r.report(run, donePR)
			r.until(r.taskIn("a1", model.TaskPaused))
			if got := r.lastDetail("a1"); !tc.want(got) {
				t.Errorf("task detail = %q", got)
			}
		})
	}
}

func TestPRRedFailLog(t *testing.T) {
	parallel(t)
	const failed = "--- FAIL: TestX"
	t.Run("GH-9_the_fix_nudge_carries_the_failed_step_log", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{log: failed}
		r.start()
		text := r.redRound(r.startPR("a1", ""), 1)
		if !strings.Contains(text, "#42 RED: failed: ci failure") || !strings.Contains(text, failed) {
			t.Errorf("fix nudge = %q, want the reasons and %q", text, failed)
		}
	})

	t.Run("GH-21_an_unreadable_log_nudges_with_a_digest_that_says_so", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		fl := &fakeFailLog{err: errors.New("gh down")}
		r.failLog = fl
		r.start()
		text := r.redRound(r.startPR("a1", ""), 1)
		if !strings.Contains(text, "#42 RED: failed: ci failure") || !strings.Contains(text, "unreadable") {
			t.Errorf("fix nudge = %q, want the reasons and the note that the log is unreadable", text)
		}
		if len(fl.asks) == 0 || slices.ContainsFunc(fl.asks, func(pr int) bool { return pr != 42 }) {
			t.Errorf("log reads = %v, want reads for PR 42 only", fl.asks)
		}
	})
}

// see SCENARIOS GH-21
func TestPRRedSuspectFeed(t *testing.T) {
	parallel(t)
	const shared = "ex.com/p.TestShared"
	const log = "test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestShared (0.01s)\n" +
		"test\tRun tests\t2026-12-01T10:00:00Z FAIL\tex.com/p\t0.1s\n"
	t.Run("GH-21_the_fix_nudge_carries_job_step_and_test", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{log: log}
		r.start()
		text := r.redRound(r.startPR("a1", ""), 1)
		for _, want := range []string{"test / Run tests", shared} {
			if !strings.Contains(text, want) {
				t.Errorf("fix nudge = %q, want %q", text, want)
			}
		}
	})

	t.Run("GH-21_a_test_failing_in_two_unrelated_tasks_queues_one_fix_task", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{log: log}
		r.start()
		a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
		r.redRound(a1, 1)
		if got := r.fixTasks(); len(got) != 0 {
			t.Fatalf("fix tasks after one task = %v, want none", got)
		}
		// a second report of the same task is not a second naming
		if _, err := r.s.recordFailingTests(t.Context(), r.cfg.Projects[0], a1, digest.Parse(log)); err != nil {
			t.Fatal(err)
		}
		if got := r.fixTasks(); len(got) != 0 {
			t.Fatalf("fix tasks after the same task named it twice = %v, want none", got)
		}
		if _, err := r.s.recordFailingTests(t.Context(), r.cfg.Projects[0], a2, digest.Parse(log)); err != nil {
			t.Fatal(err)
		}
		fixes := r.fixTasks()
		if len(fixes) != 1 || !strings.Contains(fixes[0].Title, shared) {
			t.Errorf("fix tasks = %v, want one for %s", fixes, shared)
		}
	})
}

// see SCENARIOS GH-17
func TestPRRedCombined(t *testing.T) {
	parallel(t)
	const body, failed = "## PR quality review - internal/x.go:3 lacks a test.", "--- FAIL: TestX"
	ciAndReview := func() forge.PR {
		pr := reviewRedPR()
		pr.Checks[0].State = forge.CheckFailure
		return pr
	}
	for _, tc := range []struct {
		name  string
		pr    forge.PR
		nudge prompt.Name
		want  []string
	}{
		{"GH-17_failed_checks_and_a_red_review_are_one_fix_nudge", ciAndReview(), prompt.NudgeFix,
			[]string{"failed: ci failure", body, failed}},
		{"GH-17_a_conflict_with_failed_checks_and_a_red_review_is_one_conflict_nudge", func() forge.PR {
			pr := ciAndReview()
			pr.Mergeable = forge.MergeableConflicted
			return pr
		}(), prompt.NudgeConflict, []string{"CONFLICTING", "failed: ci failure", body, failed, "origin/main"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig(), tc.pr)
			r.reviewText = &fakeReviewText{text: body}
			r.failLog = &fakeFailLog{log: failed}
			r.start()
			run := r.startPR("a1", "")
			text := r.redRound(run, 1)
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("nudge lacks %q:\n%s", want, text)
				}
			}
			if diff := cmp.Diff([]string{string(tc.nudge)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
				t.Errorf("nudges (-want +got):\n%s", diff)
			}
			if b := r.run(run.ID).Budget; b.FixRounds != 1 || b.ReviewNudges != 0 {
				t.Errorf("fix rounds %d, review nudges %d; want one fix round and no review nudge", b.FixRounds,
					b.ReviewNudges)
			}
		})
	}
}

func TestPRRed(t *testing.T) {
	parallel(t)
	t.Run("GH-9_OC-8_red_CI_fix_nudges_then_a_fresh_run_then_paused", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.start()
		run := r.startPR("a1", "")
		for n := 1; n <= 3; n++ {
			check := fmt.Sprintf("ci%d", n)
			r.f.answer(causePR(check, n))
			for i := 1; i <= testBudgets.FixRoundsPerRun; i++ {
				text := r.redRound(run, i)
				if !strings.Contains(text, "#42 RED: failed: "+check+" failure") {
					t.Errorf("run %d fix nudge %d = %q, want the reasons", n, i, text)
				}
			}
			if got := r.run(run.ID).Budget.FixRounds; got != testBudgets.FixRoundsPerRun {
				t.Errorf("run %d fix rounds = %d, want %d", n, got, testBudgets.FixRoundsPerRun)
			}
			r.reportEdited(run)
			if n == 3 {
				break
			}
			next := RunID("a1", n+1)
			r.until(r.runIn(next, model.RunWorking))
			if got := r.startSpec(AgentName("a1", n+1)).Prompt; !strings.Contains(got, "PR #42 is open") {
				t.Errorf("run %d prompt lacks the open PR:\n%s", n+1, got)
			}
			run = r.run(next)
		}
		r.until(r.taskIn("a1", model.TaskPaused))
		want := PausedDetail + "a1-3: fix budget spent: fix round 3 of 2; 3 of 3 runs used"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		nudges := r.events("a1", model.EventWorkerNudged)
		if len(nudges) != 6 || slices.ContainsFunc(nudges, func(n string) bool { return n != string(prompt.NudgeFix) }) {
			t.Errorf("nudges = %q, want six %s", nudges, prompt.NudgeFix)
		}
		r.noMerge()
	})

	// see SCENARIOS GH-10, OC-8
	review := []struct{ name, kind string }{
		{"GH-10_a_review_red_does_not_use_the_fix_budget_up_to_3_then_paused", ""},
		{"OC-8_an_opencode_review_red_sends_the_reviewer_text", kindOC},
	}
	for _, tc := range review {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig(), reviewRedPR())
			r.start()
			run := r.startPR("a1", tc.kind)
			for i := 1; i <= ReviewNudges; i++ {
				if text := r.reviewRound(run, i); !strings.Contains(text, "review: not ready: "+reviewNote) {
					t.Errorf("review nudge %d = %q, want the reviewer's text", i, text)
				}
			}
			r.report(run, donePR)
			r.until(r.taskIn("a1", model.TaskPaused))
			b := r.run(run.ID).Budget
			if b.FixRounds != 0 || b.ReviewNudges != ReviewNudges {
				t.Errorf("budget = %+v, want no fix round and %d review nudges", b, ReviewNudges)
			}
			if got := r.lastDetail("a1"); !strings.HasPrefix(got, PausedDetail+"a1-1: #42 RED: review: not ready") {
				t.Errorf("task detail = %q, want paused with the review", got)
			}
			if runs := r.runs("a1"); len(runs) != 1 {
				t.Errorf("runs = %d, want the one run", len(runs))
			}
			r.noMerge()
		})
	}

	t.Run("CF-1_one_conflict_nudge_from_the_CI_budget_then_a_re-gate_and_a_merge", func(t *testing.T) {
		r := prRig(t, mergeConfig(), conflictPR(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		if !strings.Contains(text, "origin/main") || !strings.Contains(text, "CONFLICTING") {
			t.Errorf("conflict nudge = %q, want merge origin/main and the reason", text)
		}
		if got := r.run(run.ID).Budget.FixRounds; got != 1 {
			t.Errorf("fix rounds = %d, want the nudge taken from the CI budget", got)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{string(prompt.NudgeConflict)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("CF-2_a_confirmed_conflict_after_the_nudge_nudges_again_instead_of_pausing", func(t *testing.T) {
		r := prRig(t, mergeConfig(), conflictPR())
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.report(run, donePR)
		if text := r.nudgedWith(run, 2); !strings.Contains(text, "origin/main") {
			t.Errorf("second conflict nudge = %q, want merge origin/main", text)
		}
		if diff := cmp.Diff([]string{string(prompt.NudgeConflict), string(prompt.NudgeConflict)},
			r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		r.noMerge()
	})

	t.Run("CF-5_a_stale_CONFLICTING_the_forge_re-read_clears_is_gated_again_not_paused", func(t *testing.T) {
		r := prRig(t, mergeConfig(), conflictPR(), conflictPR(), greenPR(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.report(run, donePR)
		r.repolled()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{string(prompt.NudgeConflict)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
	})

	t.Run("CF-6_a_CONFLICTING_branch_that_already_holds_the_base_head_is_gated_again_not_paused", func(t *testing.T) {
		r := prRig(t, mergeConfig(), conflictPR(), conflictPR(), conflictPR(), greenPR())
		r.branches = &containingBranches{}
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.report(run, donePR)
		r.repolled()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{string(prompt.NudgeConflict)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
	})

	t.Run("CF-3_a_conflict_at_the_merge_re-gate_gets_the_conflict_nudge_then_merges", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR(), conflictPR(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		r.ghostLock()
		r.report(run, donePR)
		r.await(r.waits)
		r.releaseGhost()
		text := r.nudgedWith(run, 1)
		if !strings.Contains(text, "CONFLICTING") {
			t.Errorf("nudge = %q, want the conflict", text)
		}
		r.until(r.taskIn("a1", model.TaskRunning))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{string(prompt.NudgeConflict)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-9_a_closed_PR_is_blocked_without_a_nudge", func(t *testing.T) {
		closed := greenPR()
		closed.State = forge.StateClosed
		r := prRig(t, mergeConfig(), closed)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail+run.Worker.Agent+": #42 RED: PR is") {
			t.Errorf("task detail = %q, want blocked with the state", got)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		r.noMerge()
	})
}

func TestPREnds(t *testing.T) {
	parallel(t)
	cases := []struct {
		name  string
		res   model.Result
		state model.TaskState
		want  string
	}{
		{"FP-3_a_PR_task_that_files_an_issue_ends_done", model.Result{Kind: model.ResultIssue, Issue: 7},
			model.TaskDone, AnalysisIssueDetail + "#7"},
		{"FP-3_a_PR_task_that_finds_nothing_ends_idle", model.Result{Kind: model.ResultNothing, Text: textNoTodo},
			model.TaskDone, IdleDetail + textNoTodo},
		{"FP-3_GH-14_a_blocked_PR_task_is_blocked_with_its_line", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "dialog"},
			model.TaskNeedsOwner, BlockedDetail + "a1-1: dialog"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig())
			r.start()
			run := r.startPR("a1", "")
			r.report(run, tc.res)
			r.until(r.taskIn("a1", tc.state))
			if got := r.lastDetail("a1"); got != tc.want {
				t.Errorf("task detail = %q, want %q", got, tc.want)
			}
			if got := r.f.prReads(); got != 0 {
				t.Errorf("PR reads = %d, want none", got)
			}
			r.noMerge()
		})
	}

	t.Run("GH-14_a_PR_another_task_reported_is_blocked", func(t *testing.T) {
		onBase := greenPR()
		onBase.HeadBranch = baseMain
		r := prRig(t, mergeConfig(), onBase, greenPR())
		r.start()
		other := r.startPR("b1", "")
		run := r.startPR("a1", "")
		r.report(other, donePR)
		r.until(r.taskIn("b1", model.TaskNeedsOwner))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, "#42 is claimed by task b1") {
			t.Errorf("task detail = %q, want claimed by b1", got)
		}
	})

	t.Run("GH-7_a_PR_whose_checks_stay_pending_is_blocked_without_a_nudge", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		r.settled()
		r.advance(30 * time.Minute)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail+"a1-1: #42 RED: still checks running") {
			t.Errorf("task detail = %q, want blocked on the wait", got)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		r.noMerge()
	})

	t.Run("WD-28_a_pending_wait_that_runs_out_takes_the_pending_timeout_path_not_the_stall_question", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		cfg.Projects[0].Budgets.State = testStateBudgets
		r := prRig(t, cfg, pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		r.settled()
		r.advance(30 * time.Minute)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail+"a1-1: #42 RED: still checks running") {
			t.Errorf("task detail = %q, want blocked on the wait", got)
		}
		if ev := r.events("a1", model.EventBudgetExceeded); len(ev) != 0 {
			t.Errorf("budget_exceeded = %q, want none", ev)
		}
	})

	t.Run("FP-6_a_project_without_gates_is_ready_with_the_gate_unread", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.gates = nil
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		if v := r.events("a1", model.EventGateVerdict); v[0] != ReadyDetail+"#42: "+GateUnreadNote {
			t.Errorf("verdict = %q, want ready with the gate unread", v[0])
		}
		r.noMerge()
	})
}

func TestPRFaults(t *testing.T) {
	parallel(t)
	t.Run("FP-6_an_unwritable_gating_state_is_retried_never_gated", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.fault("tasks", "UPDATE")
		r.report(run, donePR)
		r.until(r.logged("gate task a1"))
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
		if v := r.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdicts = %q, want none", v)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("GH-9_FP-6_an_unwritable_fix_round_sends_no_nudge", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.start()
		run := r.startPR("a1", "")
		r.fault("timers", "INSERT")
		r.report(run, donePR)
		r.until(r.logged("send a1 back to work"))
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want none", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want gating", got)
		}
	})
}

func TestPRWriteFaults(t *testing.T) {
	parallel(t)
	manual := mergeConfig()
	manual.Projects[0].OCMerge = config.OCMergeManual
	cases := []struct {
		name, kind, trigger, line string
		cfg                       config.Config
		pr                        forge.PR
	}{
		{"FP-6_an_unwritable_head_adoption_is_never_gated", "",
			`BEFORE UPDATE OF branch ON runs`, "adopt the head of a1-run-1", mergeConfig(), greenPR()},
		{"GH-9_FP-6_an_unwritable_working_run_sends_no_nudge", "",
			`BEFORE UPDATE OF state ON runs WHEN NEW.state = 'working'`, "send a1 back to work", mergeConfig(), redPR()},
		{"GH-9_FP-6_an_unwritable_running_task_sends_no_nudge", "",
			`BEFORE UPDATE OF state ON tasks WHEN NEW.state = 'running'`, "send a1 back to work", mergeConfig(), redPR()},
		{"GH-13_FP-6_an_unwritable_green_verdict_never_merges", "",
			`BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = 'gate_verdict')`, "record the gate verdict of a1", mergeConfig(),
			greenPR()},
		{"OC-7_FP-6_an_unwritable_ready_verdict_never_merges", kindOC,
			`BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = 'gate_verdict')`, "record the gate verdict of a1", manual, greenPR()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, tc.cfg, tc.pr)
			r.start()
			run := r.startPR("a1", tc.kind)
			r.sql(`CREATE TRIGGER fault_when ` + tc.trigger + ` BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
			r.report(run, donePR)
			r.until(r.logged(tc.line))
			if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
				t.Errorf("prompts = %q, want none", got)
			}
			if got := r.log.all(); len(got) != 0 {
				t.Errorf("merges = %v, want none", got)
			}
		})
	}
}

// oldBranch is a task branch other than the PR head.
const oldBranch = "feat/old"

func TestPRContinuedHead(t *testing.T) {
	parallel(t)
	cases := []struct {
		name   string
		branch string
		pr     int
		want   string
	}{
		{name: "GH-15_a_PR_other_than_the_tasks_is_blocked", branch: headBranch, pr: 7,
			want: "#42 is not the task's PR #7"},
		{name: "GH-15_a_head_other_than_the_tasks_branch_is_blocked", branch: oldBranch, pr: 42,
			want: "#42 heads feat/alpha-42, not the task's branch " + oldBranch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig(), greenPR())
			r.start()
			task := ownerTask("a1")
			task.Branch, task.PR = tc.branch, tc.pr
			r.addTask(task)
			r.until(r.runIn(RunID("a1", 1), model.RunWorking))
			run := r.run(RunID("a1", 1))
			r.report(run, donePR)
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			if got := r.lastDetail("a1"); !strings.Contains(got, tc.want) {
				t.Errorf("task detail = %q, want %q", got, tc.want)
			}
			r.noMerge()
		})
	}
	t.Run("GH-15_the_tasks_own_PR_and_branch_are_gated", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR())
		r.start()
		task := ownerTask("a1")
		task.Branch, task.PR = headBranch, 42
		r.addTask(task)
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		r.report(r.run(RunID("a1", 1)), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

// containingBranches answers that every branch already holds the base head.
type containingBranches struct{ fakeBranchWork }

func (*containingBranches) ContainsBase(context.Context, config.Project, string, string) (bool, error) {
	return true, nil
}

// repolled waits for the re-gate timer a not confirmed conflict arms and fires it.
func (r *mergeRig) repolled() {
	r.t.Helper()
	r.until(func() bool { _, ok := r.timers("a1")[gate.TimerPoll]; return ok })
	r.advance(ReviewRepoll)
}

func TestPRFromNewBranchIsAdopted(t *testing.T) {
	parallel(t)
	t.Run("GH-31_a_PR_from_another_branch_than_the_run_branch_is_gated_and_its_branch_adopted", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, "feat/other") })
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.run(run.ID).Branch; got != headBranch {
			t.Errorf("run branch = %q, want the PR head %q", got, headBranch)
		}
		if got := r.task("a1").Branch; got != headBranch {
			t.Errorf("task branch = %q, want the PR head %q", got, headBranch)
		}
	})

	t.Run("GH-31_the_next_spawn_prepares_the_worktree_on_the_adopted_branch", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, "feat/other") })
		r.report(run, donePR)
		r.until(func() bool { return r.task("a1").Branch == headBranch })
		task := r.task("a1")
		tree, ok := treeOf(r.cfg.Projects[0], task, "")
		if !ok || tree.Branch != headBranch || !tree.Adopt {
			t.Errorf("next tree = %+v (%v), want branch %q adopted", tree, ok, headBranch)
		}
	})

	t.Run("GH-31_a_PR_another_task_claims_is_still_blocked", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR())
		r.start()
		other := r.startPR("b1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, other.ID, headBranch) })
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, "feat/other") })
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.task("a1").Branch; got != "" {
			t.Errorf("task branch = %q, want none for a blocked PR", got)
		}
	})
}

// lintFindingsLog is a failed lint job with n findings: n distinct messages, each reported twice.
func lintFindingsLog(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "lint\tgolangci-lint\t2026-12-01T10:00:02Z internal/x/f%d.go:%d:2: use X instead of Y%d (forbidigo)\n", i, i+1, i)
		fmt.Fprintf(&b, "lint\tgolangci-lint\t2026-12-01T10:00:02Z internal/x/g%d.go:%d:2: use X instead of Y%d (forbidigo)\n", i, i+1, i)
	}
	return b.String()
}

func TestPRRedLintFindings(t *testing.T) {
	parallel(t)
	t.Run("GH-71_a_red_lint_check_hands_its_findings_and_the_instruction_to_the_worker", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{log: lintFindingsLog(3)}
		r.start()
		text := r.redRound(r.startPR("a1", ""), 1)
		for i := 0; i < 3; i++ {
			if want := fmt.Sprintf("internal/x/f%d.go:%d:2: use X instead of Y%d (forbidigo)", i, i+1, i); !strings.Contains(text, want) {
				t.Errorf("fix nudge = %q, want the finding %q", text, want)
			}
		}
		if !strings.Contains(text, prompt.LintInstruction) {
			t.Errorf("fix nudge = %q, want %q", text, prompt.LintInstruction)
		}
	})

	t.Run("GH-71_200_findings_are_capped_to_the_setting_and_the_rest_is_counted", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{log: lintFindingsLog(200)}
		r.start()
		text := r.redRound(r.startPR("a1", ""), 1)
		_, block, _ := strings.Cut(text, prompt.LintHeading)
		if got := strings.Count(block, "(forbidigo)"); got != 60 {
			t.Errorf("findings in the fix nudge = %d, want the default 60", got)
		}
		if !strings.Contains(text, "140 more findings") {
			t.Errorf("fix nudge = %q, want the count of the 140 left out", text)
		}
	})

	t.Run("GH-71_an_unreadable_log_leaves_the_prompt_as_it_was", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{err: errors.New("gh down")}
		r.start()
		text := r.redRound(r.startPR("a1", ""), 1)
		if strings.Contains(text, prompt.LintInstruction) || strings.Contains(text, "(forbidigo)") {
			t.Errorf("fix nudge = %q, want no lint block", text)
		}
	})
}

func TestPRForeignBranchIsAdoptedOrRefused(t *testing.T) {
	parallel(t)
	foreign := func(t *testing.T) (*mergeRig, model.OwnerQuestion) {
		r := prRig(t, mergeConfig(), greenPR())
		r.withOwner()
		r.start()
		task := ownerTask("a1")
		task.Branch = oldBranch
		r.addTask(task)
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		r.report(r.run(RunID("a1", 1)), donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		var q model.OwnerQuestion
		r.until(func() bool {
			var err error
			q, err = r.st.OpenTaskQuestion(t.Context(), "a1")
			return err == nil && q.Kind == model.QuestionStuck
		})
		return r, q
	}
	t.Run("GH-64_a_PR_on_a_foreign_branch_asks_adopt_or_close_never_retry_gate", func(t *testing.T) {
		r, q := foreign(t)
		var got []string
		for _, o := range q.Options {
			got = append(got, o.Label)
		}
		want := []string{"adopt branch " + headBranch, "close PR, keep branch", "cancel"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("options (-want +got):\n%s", diff)
		}
		if q.Cause == model.StopTransient {
			t.Errorf("question is retryable, want a refusal no retry clears")
		}
		if q.Options[q.Recommended].Label != want[0] {
			t.Errorf("recommended %q, want %q", q.Options[q.Recommended].Label, want[0])
		}
		r.noMerge()
	})
	t.Run("GH-64_adopt_sets_the_branch_and_PR_and_the_gate_reads_the_new_PR", func(t *testing.T) {
		r, _ := foreign(t)
		if _, err := r.owner().Answer(t.Context(), "a1", "1", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.task("a1"); got.Branch != headBranch || got.PR != 42 {
			t.Errorf("task branch, PR = %q, %d, want %q, 42", got.Branch, got.PR, headBranch)
		}
		if got := r.run(RunID("a1", 1)).Branch; got != headBranch {
			t.Errorf("run branch = %q, want %q", got, headBranch)
		}
	})
	t.Run("GH-64_close_PR_keeps_the_branch_and_resumes_the_task", func(t *testing.T) {
		r, _ := foreign(t)
		if _, err := r.owner().Answer(t.Context(), "a1", "2", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := r.task("a1"); got.Branch != oldBranch || got.PR != 0 {
			t.Errorf("task branch, PR = %q, %d, want feat/old, 0", got.Branch, got.PR)
		}
		r.noMerge()
	})
}
