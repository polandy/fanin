package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

var errStatusDown = errors.New("forge: post status: 502 bad gateway")

// tasteReason is the reason of an arbiter ruling that sends a blocker to the owner.
const tasteReason = "naming is taste"

func (r *fakeReviewer) Accept(_ context.Context, _ config.Project, pr int, head string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.acceptErr != nil {
		return r.acceptErr
	}
	if pr != prNumber {
		return errors.New("accept a PR fanin does not gate")
	}
	r.accepts = append(r.accepts, head)
	r.f.answer(greenAt(head))
	return nil
}

func (r *fakeReviewer) accepted() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.accepts...)
}

// stateTrail lists the states the task_state events of task id moved it to, oldest first.
func (r *mergeRig) stateTrail(id model.TaskID) []model.TaskState {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []model.TaskState
	for _, ev := range evs {
		if ev.Type == model.EventTaskState {
			out = append(out, ev.To)
		}
	}
	return out
}

// statusOf is the ledger status of blocker id on PR pr.
func (r *mergeRig) statusOf(pr int, id string) model.BlockerStatus {
	r.t.Helper()
	for _, b := range r.ledgerOf(pr) {
		if b.ID == id {
			return b.Status
		}
	}
	r.t.Fatalf("no blocker %s in the ledger of #%d", id, pr)
	return ""
}

// decisionPark plays one review round whose owner-decision blocker B1 parks the PR on head h1.
func decisionPark(t *testing.T) (*mergeRig, *fakeReviewer, model.Run) {
	t.Helper()
	r, rv := blockerRig(t, []model.Blocker{openBlocker("B1", model.BlockerOwnerDecision)})
	r.withOwner()
	r.start()
	run := r.startPR("a1", "")
	r.report(run, donePR)
	r.until(r.taskIn("a1", model.TaskPaused))
	return r, rv, run
}

// see SCENARIOS OC-50
func TestBlockerOwnerAccept(t *testing.T) {
	parallel(t)
	t.Run("OC-50_an_accept_whose_review_status_cannot_be_posted_goes_to_the_owner_with_the_error", func(t *testing.T) {
		r, rv, _ := decisionPark(t)
		rv.mu.Lock()
		rv.acceptErr = errStatusDown
		rv.mu.Unlock()
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if d := r.lastDetail("a1"); !strings.HasPrefix(d, GateErrorDetail) || !strings.Contains(d, errStatusDown.Error()) {
			t.Errorf("task detail = %q, want the gate error with %q", d, errStatusDown)
		}
		if got := r.statusOf(prNumber, "B1"); got != model.BlockerAccepted {
			t.Errorf("B1 = %s, want %s", got, model.BlockerAccepted)
		}
		r.noMerge()
	})

	t.Run("OC-50_an_accepted_owner_decision_ends_the_dispute_and_the_gate_goes_on_without_a_second_review", func(t *testing.T) {
		r, rv, run := decisionPark(t)
		if got := r.run(run.ID).State; got != model.RunReported {
			t.Errorf("parked run = %s, want it kept %s", got, model.RunReported)
		}
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		if got := r.statusOf(prNumber, "B1"); got != model.BlockerAccepted {
			t.Errorf("B1 = %s, want %s", got, model.BlockerAccepted)
		}
		want := []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPaused, model.TaskRunning,
			model.TaskGating, model.TaskPostMerge, model.TaskDone}
		if d := cmp.Diff(want, r.stateTrail("a1")); d != "" {
			t.Errorf("state trail (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]string{"h1"}, rv.reviewed()); d != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]string{"h1"}, rv.accepted()); d != "" {
			t.Errorf("accepted heads (-want +got):\n%s", d)
		}
		if got := r.events("a1", model.EventArbiterRuled); len(got) != 0 {
			t.Errorf("arbiter_ruled = %q, want none", got)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
			t.Errorf("questions asked = %q, want only the blocker question", got)
		}
	})

	t.Run("OC-50_fix_it_in_this_PR_sends_the_worker_back_to_the_blocker", func(t *testing.T) {
		r, rv, run := decisionPark(t)
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "1")
		if got := r.nudgedWith(run, 1); !strings.Contains(got, "B1") {
			t.Errorf("nudge = %q, want the blocker B1", got)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		if got := r.statusOf(prNumber, "B1"); got != model.BlockerOpen {
			t.Errorf("B1 = %s, want %s", got, model.BlockerOpen)
		}
		if got := rv.accepted(); len(got) != 0 {
			t.Errorf("accepted heads = %q, want none", got)
		}
	})

	t.Run("OC-50_an_answer_after_the_worker_is_gone_ends_its_run_and_queues_the_task_when_a_second_blocker_stands", func(t *testing.T) {
		r, _ := blockerRig(t, []model.Blocker{openBlocker("B1", model.BlockerOwnerDecision),
			openBlocker("B2", model.BlockerMustFix)})
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventGone})
		r.closeFeed(run.Worker.Agent)
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.until(r.hasEvent("a1", model.EventTaskResumed))
		if got := r.run(run.ID).State; !got.Terminal() {
			t.Errorf("gone run = %s, want it ended", got)
		}
		if got := r.statusOf(prNumber, "B1"); got != model.BlockerAccepted {
			t.Errorf("B1 = %s, want %s", got, model.BlockerAccepted)
		}
		if got := r.statusOf(prNumber, "B2"); got != model.BlockerOpen {
			t.Errorf("B2 = %s, want %s", got, model.BlockerOpen)
		}
		if got := r.events("a1", model.EventGateRetried); len(got) != 0 {
			t.Errorf("gate_retried = %q, want none for a gone worker", got)
		}
	})

	t.Run("OC-69_an_accept_with_the_worker_gone_gates_the_same_head_without_a_new_worker_run", func(t *testing.T) {
		r, rv, run := decisionPark(t)
		r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventGone})
		r.closeFeed(run.Worker.Agent)
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		if d := cmp.Diff([]string{"h1"}, rv.accepted()); d != "" {
			t.Errorf("accepted heads (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]string{"h1"}, rv.reviewed()); d != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", d)
		}
		if got := r.events("a1", model.EventTaskResumed); len(got) != 0 {
			t.Errorf("task_resumed = %q, want none: no worker run is queued", got)
		}
	})

	t.Run("OC-50_an_accepted_arbiter_park_is_not_sent_to_the_arbiter_again", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false,
			arbiter.Ruling{ID: "B1", Verdict: arbiter.VerdictOwnerDecision, Reason: tasteReason})}}
		r := arbiterRig(t, "decide", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv := r.reviewer.(*fakeReviewer)
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.taskIn("a1", model.TaskPaused))
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		if got := r.statusOf(prNumber, "B1"); got != model.BlockerAccepted {
			t.Errorf("B1 = %s, want %s", got, model.BlockerAccepted)
		}
		if got := r.events("a1", model.EventArbiterRuled); len(got) != 1 {
			t.Errorf("arbiter_ruled = %q, want only the ruling that parked", got)
		}
		if d := cmp.Diff([]string{"h1", "h2", "h3"}, rv.reviewed()); d != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]string{"h3"}, rv.accepted()); d != "" {
			t.Errorf("accepted heads (-want +got):\n%s", d)
		}
	})

	t.Run("OC-50_a_review_in_dispute_is_not_nudged_while_the_arbiter_rules_so_the_park_keeps_a_reported_run", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false,
			arbiter.Ruling{ID: "B1", Verdict: arbiter.VerdictOwnerDecision, Reason: tasteReason})},
			wait: make(chan struct{})}
		r := arbiterRig(t, "decide", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		r.blockerRound(run, 2)
		nudges := func() int { return len(r.rt.sent(run.Worker.Agent)) }
		before := nudges()
		r.f.answer(noReviewPR("h3"))
		r.report(run, donePR)
		polling := func() bool {
			timers, err := r.st.ArmedTimers(r.t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return slices.ContainsFunc(timers, func(tm store.Timer) bool {
				return tm.TaskID == "a1" && tm.Kind == gate.TimerPoll
			})
		}
		r.untilOff(func() bool { return nudges() > before || polling() })
		if n := nudges(); n != before {
			t.Fatalf("nudges = %d, want the %d of the rounds before: the arbiter's ruling decides the third", n, before)
		}
		close(ar.wait)
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := r.run(run.ID).State; got != model.RunReported {
			t.Errorf("parked run = %s, want it kept %s", got, model.RunReported)
		}
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("OC-50_a_late_paused_event_asks_no_stuck_question_for_a_park_the_owner_already_answered", func(t *testing.T) {
		r, _, _ := decisionPark(t)
		parked, err := r.st.LastTaskEvent(t.Context(), "a1", model.EventTaskState)
		if err != nil {
			t.Fatal(err)
		}
		var asked []model.OwnerQuestion
		r.onLoop(func(ctx context.Context) {
			answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
			if err = r.s.onStoreEvent(ctx, parked); err != nil {
				return
			}
			asked, err = r.st.TaskQuestions(ctx, "a1")
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(asked) != 1 {
			t.Errorf("questions = %d, want only the blocker question: its answer is handled next", len(asked))
		}
		r.until(r.taskIn("a1", model.TaskDone))
	})
}
