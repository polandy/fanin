package sched

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// The check names of the CI budget tests.
const (
	chkUnit = "unit"
	chkE2E1 = "e2e-1"
	chkE2E2 = "e2e-2"
)

func queuedCheck(name string) forge.Check {
	return forge.Check{Name: name, State: forge.CheckPending, Queued: true}
}

func runningCheck(name string, at time.Time) forge.Check {
	return forge.Check{Name: name, State: forge.CheckPending, UpdatedAt: at, StartedAt: at}
}

// ciPR is a reviewed PR on head whose CI checks are checks, as the fake forge answers it.
func ciPR(head string, checks ...forge.Check) forge.PR {
	pr := greenPR()
	pr.HeadSHA = head
	pr.Checks = append(slices.Clone(checks), forge.Check{Name: gate.ReviewContext, State: forge.CheckSuccess,
		UpdatedAt: epoch})
	return pr
}

// read keeps what a pending gate read of pr saw, as the gate turn does, at the clock's now.
func (r *budgetRig) read(pr forge.PR) {
	r.h.t.Helper()
	tap := &ciTap{pr: pr, ok: true}
	step := gate.Step{Result: gate.Result{Verdict: gate.Pending}}
	if err := r.s.noteReading(r.h.t.Context(), projAlpha, budgetTask, pr.Number, baseMain, tap, step, nil); err != nil {
		r.h.t.Fatal(err)
	}
	r.sync()
}

// quietUntil fails the test when the task got a budget_exceeded or a budget note by d after the epoch.
func (r *budgetRig) quietUntil(d time.Duration) {
	r.h.t.Helper()
	r.at(d)
	if n, q := len(r.exceeded()), len(r.notes()); n != 0 || q != 0 {
		r.h.t.Fatalf("at +%s: %d budget_exceeded, %d notes (%+v); want none", d, n, q, r.notes())
	}
}

// asked fails the test unless the task has exactly one budget note, of phase.
func (r *budgetRig) asked(phase model.BudgetPhase) notify.Note {
	r.h.t.Helper()
	ev, ns := r.exceeded(), r.notes()
	if len(ev) != 1 || ev[0].Attrs[model.AttrBudgetPhase] != string(phase) || len(ns) != 1 {
		r.h.t.Fatalf("budget_exceeded = %+v, notes = %+v; want one of phase %s", ev, ns, phase)
	}
	return ns[0]
}

// see SCENARIOS WD-33
func TestStateBudgetCIBacklog(t *testing.T) {
	parallel(t)
	t.Run("WD-33_all_queued_runs_wait_past_ci_pending_and_ask_once_as_a_runner_backlog", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.read(ciPR("h1", forge.Check{Name: chkUnit, State: forge.CheckSuccess, UpdatedAt: epoch},
			queuedCheck(chkE2E1), queuedCheck(chkE2E2)))
		if rec := r.h.gateRecord(budgetTask); !rec.Reading.Backlog() || !rec.Reading.QueuedSince.Equal(epoch) {
			t.Fatalf("reading = %+v, want a backlog since %v", rec.Reading, epoch)
		}
		r.quietUntil(2 * time.Minute)
		r.quietUntil(2 * time.Hour)
		r.quietUntil(8*time.Hour - time.Second)
		r.at(8 * time.Hour)
		q := r.asked(model.PhaseCIBacklog)
		if text := strings.ToLower(q.Text); strings.Contains(text, "re-run") || !strings.Contains(text, "wait: the check runs") {
			t.Errorf("note = %q, want a runner backlog that recommends waiting, never a re-run", q.Text)
		}
		r.at(24 * time.Hour)
		r.asked(model.PhaseCIBacklog)
	})

	t.Run("WD-33_a_finished_job_on_the_same_head_keeps_the_backlog_start", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.read(ciPR("h1", queuedCheck(chkE2E1), queuedCheck(chkE2E2)))
		r.at(time.Hour)
		r.read(ciPR("h1", forge.Check{Name: chkE2E1, State: forge.CheckSuccess, UpdatedAt: epoch.Add(time.Hour)},
			queuedCheck(chkE2E2)))
		if got := r.h.gateRecord(budgetTask).Reading.QueuedSince; !got.Equal(epoch) {
			t.Fatalf("queued_since = %v, want %v", got, epoch)
		}
		r.at(8 * time.Hour)
		r.asked(model.PhaseCIBacklog)
	})

	t.Run("WD-33_mixed_queued_and_in_progress_runs_are_ci_pending", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.read(ciPR("h1", queuedCheck(chkE2E1), runningCheck(chkE2E2, epoch)))
		r.quietUntil(2*time.Hour - time.Second)
		r.at(2 * time.Hour)
		q := r.asked(model.PhaseCIPending)
		if !strings.Contains(q.Text, "re-run") {
			t.Errorf("question = %q, want the stalled run's re-run advice", q.Text)
		}
	})

	t.Run("WD-33_a_started_run_without_progress_still_asks", func(t *testing.T) {
		r := gatingBudgetRig(t)
		pr := ciPR("h1", runningCheck(chkE2E1, epoch), runningCheck(chkE2E2, epoch))
		r.read(pr)
		r.at(time.Hour)
		r.read(pr) // the same answer is no progress
		r.quietUntil(2*time.Hour - time.Second)
		r.at(2 * time.Hour)
		r.asked(model.PhaseCIPending)
	})

	t.Run("WD-33_a_backlog_whose_run_starts_counts_ci_pending_from_the_start", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.read(ciPR("h1", queuedCheck(chkE2E1)))
		r.quietUntil(5 * time.Hour)
		r.read(ciPR("h1", runningCheck(chkE2E1, epoch.Add(5*time.Hour))))
		if r.h.gateRecord(budgetTask).Reading.Backlog() {
			t.Fatal("a started run still reads as a backlog")
		}
		r.quietUntil(7*time.Hour - time.Second)
		r.at(7 * time.Hour)
		r.asked(model.PhaseCIPending)
	})
}

// see SCENARIOS WD-33
func TestStateBudgetCIRunsAreNoGateRead(t *testing.T) {
	parallel(t)
	t.Run("WD-33_running_checks_without_a_wait_are_no_gate_read_stall_and_restarts_count_as_progress", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.s.gates[budgetTask] = gate.State{} // between two turns: no wait timer, no kept wait
		r.read(ciPR("h1", forge.Check{Name: chkUnit, State: forge.CheckSuccess, UpdatedAt: epoch},
			runningCheck(chkE2E1, epoch)))
		r.quietUntil(2 * time.Minute)
		r.quietUntil(110 * time.Minute)
		// A merge to main updated the branch: the checks restart on a new head.
		r.read(ciPR("h2", runningCheck(chkUnit, epoch.Add(110*time.Minute)),
			runningCheck(chkE2E1, epoch.Add(110*time.Minute))))
		r.quietUntil(220 * time.Minute)
		r.read(ciPR("h3", queuedCheck(chkUnit), queuedCheck(chkE2E1)))
		r.quietUntil(220*time.Minute + 8*time.Hour - time.Second)
		r.at(220*time.Minute + 8*time.Hour)
		r.asked(model.PhaseCIBacklog)
	})

	t.Run("WD-33_a_stalled_run_without_a_wait_asks_ci_pending_never_gate_read", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.s.gates[budgetTask] = gate.State{}
		r.read(ciPR("h1", runningCheck(chkE2E1, epoch)))
		r.quietUntil(2*time.Hour - time.Second)
		r.at(2 * time.Hour)
		r.asked(model.PhaseCIPending)
	})

	t.Run("WD-33_a_gate_read_counts_from_the_last_reading_change", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.at(time.Minute)
		r.read(ciPR("h1", forge.Check{Name: chkUnit, State: forge.CheckSuccess, UpdatedAt: epoch}))
		r.quietUntil(3*time.Minute - time.Second)
		r.at(3 * time.Minute)
		r.asked(model.PhaseGateRead)
	})

	t.Run("WD-33_a_reading_from_before_the_gating_stay_is_ignored", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.read(ciPR("h1", queuedCheck(chkE2E1)))
		r.at(time.Hour)
		r.state(model.TaskRunning, model.TaskGating)
		r.quietUntil(time.Hour + 2*time.Minute - time.Second)
		r.at(time.Hour + 2*time.Minute)
		r.asked(model.PhaseGateRead)
	})
}
