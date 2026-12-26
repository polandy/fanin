package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// lastReviewed is the head of the review red that finds the nudges spent.
const lastReviewed = "head4"

// headSaved is the head a save pushed past the reviewed one.
const headSaved = "head5"

// savedPauseRig is a PR task whose review nudges are spent; its next report is gated on lastReviewed and pauses it.
// Its save leaves remote on origin.
func savedPauseRig(t *testing.T, remote string) (*mergeRig, *fakeBranchWork, model.Run) {
	t.Helper()
	r, bw := unpushedRig(t, reviewRedPR())
	bw.remote = remote
	r.start()
	run := r.startPR("a1", "")
	for i := 1; i <= ReviewNudges; i++ {
		r.reviewRound(run, i)
	}
	r.f.answer(headed(reviewRedPR(), lastReviewed))
	return r, bw, run
}

// see SCENARIOS AW-65
func TestReviewPauseSavesANewerHead(t *testing.T) {
	parallel(t)
	trail := func(heads ...string) []string {
		return startedOn(append([]string{"head1", "head2", "head3"}, heads...)...)
	}

	t.Run("AW-65_a_save_that_pushes_a_newer_head_gates_it_without_a_worker_or_a_question", func(t *testing.T) {
		r, bw, run := savedPauseRig(t, headSaved)
		bw.during = func() { r.f.answer(headed(pendingPR(), headSaved)) }
		r.report(run, donePR)
		r.gateStarts(5)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		if d := cmp.Diff(trail(lastReviewed, headSaved), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
		if got := len(r.events("a1", model.EventWorkSaved)); got != 1 {
			t.Errorf("work_saved = %d, want 1", got)
		}
		if n := len(r.events("a1", model.EventQuestionAsked)); n != 0 {
			t.Errorf("questions asked = %d, want none", n)
		}
		cur := r.run(run.ID)
		if cur.State != model.RunReported || cur.Budget.ReviewNudges != ReviewNudges || len(r.runs("a1")) != 1 {
			t.Errorf("run = %s with %d review nudges of %d runs; want the one reported run, its budget kept", cur.State,
				cur.Budget.ReviewNudges, len(r.runs("a1")))
		}
		r.noBackground()
		r.f.answer(headed(greenPR(), headSaved))
		r.readsAgain()
		r.nextTimer(gate.TimerSettle)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("AW-65_a_not_ready_review_of_the_saved_head_pauses_again_with_the_question", func(t *testing.T) {
		r, bw, run := savedPauseRig(t, headSaved)
		bw.during = func() { r.f.answer(headed(reviewRedPR(), headSaved)) }
		r.report(run, donePR)
		q := r.stuckQuestion("a1")
		if !strings.Contains(q.Question, "review nudges spent: 3 of 3") {
			t.Errorf("question = %q, want the spent review nudges", q.Question)
		}
		r.quiet()
		if d := cmp.Diff(trail(lastReviewed, headSaved), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
		if got := r.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("run = %s, want %s", got, model.RunCanceled)
		}
		if got := len(bw.calls()); got != 1 {
			t.Errorf("saves = %d, want one: the worker is closed by then", got)
		}
	})

	t.Run("AW-65_a_run_a_head_move_reported_is_gated_on_the_saved_head_too", func(t *testing.T) {
		r, bw, _ := savedPauseRig(t, headSaved)
		bw.during = func() { r.f.answer(headed(greenPR(), headSaved)) }
		r.advance(ReconcileEvery)
		r.until(r.taskIn("a1", model.TaskDone))
		if d := cmp.Diff(trail(lastReviewed, headSaved), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
	})

	t.Run("AW-65_a_closed_worker_is_not_replaced_while_the_forge_still_shows_the_reviewed_head", func(t *testing.T) {
		r, _, run := savedPauseRig(t, headSaved)
		r.report(run, donePR)
		r.headDue()
		r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventGone})
		r.closeFeed(run.Worker.Agent)
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Fatalf("task = %s, want %s until the forge shows the saved head", got, model.TaskRunning)
		}
		r.advance(ReconcileEvery)
		r.noBackground()
		r.f.answer(headed(greenPR(), headSaved))
		var due time.Time
		r.until(func() bool { due = r.timers("a1")[TimerHeadRetry]; return due.After(r.clk.Now()) })
		r.advance(due.Sub(r.clk.Now()))
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.runs("a1")); got != 1 {
			t.Errorf("runs = %d, want the one reported run", got)
		}
		if d := cmp.Diff(trail(lastReviewed, headSaved), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
	})

	for _, tc := range []struct {
		name, remote, saved string
		remoteErr, stopErr  error
	}{
		{"no_new_commit_asks_as_before", lastReviewed, "nothing uncommitted", nil, nil},
		{"an_unreadable_head_asks_and_is_named", "", "PR head unreadable after the save: no route", errors.New("no route"), nil},
		{"a_worker_that_cannot_be_stopped_saves_nothing_and_asks", headSaved, "", nil, errPaneGone},
	} {
		t.Run("AW-65_"+tc.name, func(t *testing.T) {
			r, bw, run := savedPauseRig(t, tc.remote)
			bw.remoteErr = tc.remoteErr
			r.rt.mu.Lock()
			r.rt.stopErr = tc.stopErr
			r.rt.mu.Unlock()
			r.report(run, donePR)
			q := r.stuckQuestion("a1")
			if !strings.Contains(q.Question, "a1 is paused: "+PausedDetail+"a1-1: #42 RED: review: not ready") {
				t.Errorf("question = %q, want the review pause", q.Question)
			}
			r.quiet()
			if d := cmp.Diff(trail(lastReviewed), r.events("a1", model.EventGateStarted)); d != "" {
				t.Errorf("gate starts (-want +got):\n%s", d)
			}
			if got := r.run(run.ID).State; got != model.RunCanceled {
				t.Errorf("run = %s, want %s", got, model.RunCanceled)
			}
			saved := r.events("a1", model.EventWorkSaved)
			if tc.saved == "" {
				if len(saved) != 0 {
					t.Errorf("work_saved = %q, want none", saved)
				}
			} else if len(saved) != 1 || !strings.Contains(saved[0], tc.saved) {
				t.Errorf("work_saved = %q, want one with %q", saved, tc.saved)
			}
		})
	}

	t.Run("AW-65_a_task_canceled_during_the_save_starts_nothing", func(t *testing.T) {
		r, bw, run := savedPauseRig(t, headSaved)
		bw.during = func() {
			err := r.st.Transition(context.WithoutCancel(t.Context()), func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "")
			})
			if err != nil {
				t.Error(err)
			}
		}
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventWorkSaved))
		r.noBackground()
		if d := cmp.Diff(trail(lastReviewed), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
		if got := r.task("a1").State; got != model.TaskCanceled {
			t.Errorf("task = %s, want %s", got, model.TaskCanceled)
		}
	})

	t.Run("AW-65_a_pause_for_the_wall_limit_stays_paused_after_a_save_that_moved_the_head", func(t *testing.T) {
		h, bw, _ := wallStopHarness(t, commitParse)
		bw.saved, bw.remote = wipHash, headSaved
		h.start()
		run := h.startOwner("a1")
		h.wallOut(run)
		h.stuckQuestion("a1")
		h.quiet()
		if got := h.task("a1").State; got != model.TaskPaused {
			t.Errorf("task = %s, want %s", got, model.TaskPaused)
		}
		if got := h.events("a1", model.EventWorkSaved); len(got) != 1 {
			t.Errorf("work_saved = %q, want one", got)
		}
	})

	t.Run("AW-65_a_red_check_on_the_saved_head_goes_to_a_fresh_run", func(t *testing.T) {
		r, bw, run := savedPauseRig(t, headSaved)
		bw.during = func() {
			r.rt.mu.Lock()
			r.rt.promptErrs = map[string]error{run.Worker.Agent: fmt.Errorf("%w: %w: gone", runtime.ErrPromptRefused,
				runtime.ErrTerminalGone)}
			r.rt.mu.Unlock()
			r.f.answer(headed(redPR(), headSaved))
		}
		r.report(run, donePR)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := r.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("run 1 = %s, want %s", got, model.RunRolledOver)
		}
	})
}
