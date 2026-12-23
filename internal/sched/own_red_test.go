package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

const (
	ownRedCheck = "e2e (shard 2)"
	ownRedSpec  = "tests/e2e/a.spec.ts"
	ownRedHead  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ownRedBase  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// mergeBaseBranches is a branch work that also answers a merge base.
type mergeBaseBranches struct {
	fakeBranchWork
	baseErr error
}

func (f *mergeBaseBranches) MergeBase(context.Context, config.Project, string) (string, error) {
	offLoop("BranchWork.MergeBase")
	return ownRedBase, f.baseErr
}

// baseCheckLog is a failed-log reader that also answers the checks of a commit.
type baseCheckLog struct {
	fakeFailLog
	checks []forge.Check
	err    error
	// when set, ChecksOn signals entered and answers once hold is closed
	entered, hold chan struct{}
}

func (f *baseCheckLog) ChecksOn(_ context.Context, _ config.Project, sha string) ([]forge.Check, error) {
	offLoop("FailLog.ChecksOn")
	if f.hold != nil {
		f.entered <- struct{}{}
		<-f.hold
	}
	return f.checks, f.err
}

func ciCheck(name string, state forge.CheckState) forge.Check {
	return forge.Check{Workflow: "ci", Name: name, State: state}
}

// ownRedCase is what one own-red report meets.
type ownRedCase struct {
	head, base []forge.Check
	baseErr    error
	checksErr  error
	prErr      error
	noMerge    bool // the branch work offers no merge base
	noPR       bool
	res        model.Result
}

// ownRed is the observed case: red on the PR head, green on the merge base, the spec inside the allowed paths.
func ownRed() ownRedCase {
	return ownRedCase{
		head: []forge.Check{ciCheck(ownRedCheck, forge.CheckFailure), ciCheck("lint", forge.CheckSuccess)},
		base: []forge.Check{ciCheck(ownRedCheck, forge.CheckSuccess)},
		res: model.Result{Kind: model.ResultBlocked, Reason: model.ReasonVerifyRedOutsideDiff,
			Test: ownRedSpec + ":43", Text: "not in my diff"},
	}
}

// ownRedRig starts a PR task that meets c and returns its working run.
func ownRedRig(t *testing.T, c ownRedCase) (*mergeRig, model.Run) {
	t.Helper()
	r := prRig(t, mergeConfig())
	work := &mergeBaseBranches{baseErr: c.baseErr}
	r.branches = work
	if c.noMerge {
		r.branches = &work.fakeBranchWork
	}
	r.failLog = &baseCheckLog{checks: c.base, err: c.checksErr}
	r.prs = &fakePRViews{pr: forge.PR{Number: prNumber, HeadSHA: ownRedHead, Checks: c.head}, err: c.prErr}
	r.withOwner()
	r.start()
	task := ownerTask("a1")
	task.AllowedPaths = []string{"tests/e2e/**"}
	if !c.noPR {
		task.PR = prNumber
	}
	r.addTask(task)
	r.until(r.runIn(RunID("a1", 1), model.RunWorking))
	return r, r.run(RunID("a1", 1))
}

// checkSentBack asserts the one own-red nudge and that nothing else happened to the task.
func (r *mergeRig) checkSentBack(run model.Run) {
	r.t.Helper()
	text := r.nudgedWith(run, 1)
	want, err := prompt.Render(prompt.NudgeOwnRed, prompt.Vars{Repo: pathAlpha, Base: baseMain, Hint: ownRedSpec})
	if err != nil {
		r.t.Fatal(err)
	}
	if text != want {
		r.t.Errorf("nudge = %q, want %q", text, want)
	}
	r.until(r.runIn(run.ID, model.RunWorking))
	if got := r.task("a1").State; got != model.TaskRunning {
		r.t.Errorf("task = %s, want %s", got, model.TaskRunning)
	}
	if got := r.events("a1", model.EventSuspectTest); len(got) != 0 {
		r.t.Errorf("suspect_test events = %q, want none", got)
	}
	tasks, err := r.st.ProjectTasks(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	if len(tasks) != 1 {
		r.t.Errorf("tasks = %d, want only the reporting one", len(tasks))
	}
	if n := r.questionsOf("a1"); n != 0 {
		r.t.Errorf("open questions = %d, want none", n)
	}
	detail := OwnRedDetail + ownRedCheck + "; head aaaaaaa, merge base bbbbbbb"
	if got := r.events("a1", model.EventWorkerNudged); !slices.Contains(got, detail) {
		r.t.Errorf("worker_nudged = %q, want %q among them", got, detail)
	}
}

func TestOwnRedSentBack(t *testing.T) {
	t.Run("BR-18_an_own_red_in_scope_sends_the_worker_back", func(t *testing.T) {
		r, run := ownRedRig(t, ownRed())
		r.report(run, ownRed().res)
		r.checkSentBack(run)
	})

	t.Run("BR-18_needs_decision_with_a_test_path_is_taken_too", func(t *testing.T) {
		c := ownRed()
		c.res.Reason = model.ReasonNeedsDecision
		r, run := ownRedRig(t, c)
		r.report(run, c.res)
		r.checkSentBack(run)
	})

	t.Run("BR-18_the_second_report_asks_once_with_resume", func(t *testing.T) {
		c := ownRed()
		r, run := ownRedRig(t, c)
		r.report(run, c.res)
		r.checkSentBack(run)
		r.report(run, c.res)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.stuckQuestion("a1")
		evs := r.eventsOf("a1", model.EventTaskState)
		attrs := evs[len(evs)-1].Attrs
		if got := attrs[model.AttrStopCause]; got != string(model.StopOwnRed) {
			t.Errorf("stop cause = %q, want %q", got, model.StopOwnRed)
		}
		if got := attrs[model.AttrResume]; got != model.AttrTrue {
			t.Errorf("resume attr = %q, want %q", got, model.AttrTrue)
		}
		if n := r.questionsOf("a1"); n != 1 {
			t.Errorf("open questions = %d, want 1", n)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 1 {
			t.Errorf("nudges = %q, want the first one only", got)
		}
	})
}

func TestOwnRedGoesTheOldWay(t *testing.T) {
	tests := []struct {
		name string
		edit func(*ownRedCase)
	}{
		{"BR-18_red_on_the_merge_base_too", func(c *ownRedCase) {
			c.base = []forge.Check{ciCheck(ownRedCheck, forge.CheckFailure)}
		}},
		{"BR-18_the_test_is_outside_the_allowed_paths", func(c *ownRedCase) { c.res.Test = "web/a.spec.ts:1" }},
		{"BR-18_the_report_carries_widen_paths", func(c *ownRedCase) { c.res.WidenPaths = []string{"web/a.ts"} }},
		{"BR-18_the_task_has_no_PR", func(c *ownRedCase) { c.noPR = true }},
		{"BR-18_nothing_is_red_on_the_head", func(c *ownRedCase) {
			c.head = []forge.Check{ciCheck(ownRedCheck, forge.CheckSuccess)}
		}},
		{"BR-18_a_check_is_pending_on_the_head", func(c *ownRedCase) {
			c.head = append(c.head, ciCheck("build", forge.CheckPending))
		}},
		{"BR-18_a_check_is_pending_on_the_merge_base", func(c *ownRedCase) {
			c.base = append(c.base, ciCheck("build", forge.CheckPending))
		}},
		{"BR-18_no_red_check_exists_on_the_merge_base", func(c *ownRedCase) {
			c.base = []forge.Check{ciCheck("e2e (shard 1)", forge.CheckSuccess)}
		}},
		{"BR-18_a_red_check_was_skipped_on_the_merge_base", func(c *ownRedCase) {
			c.base = []forge.Check{ciCheck(ownRedCheck, forge.CheckSkipped)}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := ownRed()
			tt.edit(&c)
			r, run := ownRedRig(t, c)
			r.report(run, c.res)
			r.checkOldWay(run)
		})
	}
}

// checkOldWay asserts the suspect test row and the verify-red nudge of a first naming.
func (r *mergeRig) checkOldWay(run model.Run) {
	r.t.Helper()
	text := r.nudgedWith(run, 1)
	r.until(r.runIn(run.ID, model.RunWorking))
	if got := r.events("a1", model.EventSuspectTest); len(got) != 1 {
		r.t.Errorf("suspect_test events = %q, want one", got)
	}
	if !strings.Contains(text, "outside your diff") {
		r.t.Errorf("nudge = %q, want the verify-red one", text)
	}
}

func TestOwnRedExpectedStatusIsNotPending(t *testing.T) {
	t.Run("BR-18_a_required_status_nobody_posted_is_not_pending", func(t *testing.T) {
		c := ownRed()
		c.head = append(c.head, forge.Check{Name: "fanin/review", State: forge.CheckPending, Expected: true})
		r, run := ownRedRig(t, c)
		r.report(run, c.res)
		r.checkSentBack(run)
	})
}

func TestOwnRedUnreadable(t *testing.T) {
	down := errors.New("git down")
	tests := []struct {
		name string
		edit func(*ownRedCase)
	}{
		{"BR-18_an_unreadable_PR_view_is_not_own_red", func(c *ownRedCase) { c.prErr = forge.ErrUnreadable }},
		{"BR-18_an_unreadable_merge_base_is_not_own_red", func(c *ownRedCase) { c.baseErr = down }},
		{"BR-18_unreadable_base_checks_are_not_own_red", func(c *ownRedCase) { c.checksErr = forge.ErrUnreadable }},
		{"BR-18_a_branch_work_without_merge_base_is_not_own_red", func(c *ownRedCase) { c.noMerge = true }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := ownRed()
			tt.edit(&c)
			r, run := ownRedRig(t, c)
			r.report(run, c.res)
			r.checkOldWay(run)
			if got := r.logs.String(); !strings.Contains(got, OwnRedUnreadLog) || !strings.Contains(got, "run_id="+string(run.ID)) {
				t.Errorf("log lacks %q with the run id", OwnRedUnreadLog)
			}
		})
	}
	t.Run("BR-18_needs_decision_that_is_not_own_red_asks_the_owner", func(t *testing.T) {
		c := ownRed()
		c.res.Reason = model.ReasonNeedsDecision
		c.checksErr = forge.ErrUnreadable
		r, run := ownRedRig(t, c)
		r.report(run, c.res)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.stuckQuestion("a1")
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges = %q, want none", got)
		}
	})
}

// awaitRead drives the loop until a held ChecksOn was entered.
func (r *mergeRig) awaitRead(f *baseCheckLog) {
	r.untilOff(func() bool {
		select {
		case <-f.entered:
			return true
		default:
			return false
		}
	})
}

// release lets a held ChecksOn answer; a second call does nothing.
func release(f *baseCheckLog) {
	select {
	case <-f.hold:
	default:
		close(f.hold)
	}
}

func TestOwnRedMovedOn(t *testing.T) {
	held := func(t *testing.T) (*mergeRig, model.Run, *baseCheckLog) {
		t.Helper()
		r, run := ownRedRig(t, ownRed())
		log, ok := r.failLog.(*baseCheckLog)
		if !ok {
			t.Fatalf("failLog = %T", r.failLog)
		}
		// Two slots: one for each of the two reads.
		log.entered, log.hold = make(chan struct{}, 2), make(chan struct{})
		t.Cleanup(func() { release(log) })
		r.report(run, ownRed().res)
		r.awaitRead(log)
		return r, run, log
	}
	t.Run("BR-18_a_task_cancelled_during_the_read_gets_no_nudge", func(t *testing.T) {
		r, run, log := held(t)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "owner")
		})
		r.until(r.taskIn("a1", model.TaskCanceled))
		release(log)
		r.noBackground()
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges = %q, want none", got)
		}
	})
	t.Run("BR-18_a_report_replaced_during_the_read_is_read_again_and_nudged_once", func(t *testing.T) {
		r, run, log := held(t)
		next := ownRed().res
		next.Text = "still red"
		r.report(run, next)
		r.awaitRead(log)
		release(log)
		r.noBackground()
		r.checkSentBack(run)
		if got := r.rt.sent(run.Worker.Agent); len(got) != 1 {
			t.Errorf("nudges = %q, want one", got)
		}
	})
}
