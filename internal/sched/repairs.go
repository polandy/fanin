package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// ReconcileMaxRepairs is how many times the pass repairs one reason on one task before it asks the owner (SCENARIOS WD-16).
const ReconcileMaxRepairs = 3

// ReconcileBackoff is the wait after the n-th repair of one reason on a task before the next step: a repair, or
// after the last one the escalation.
var ReconcileBackoff = [ReconcileMaxRepairs]time.Duration{ReconcileEvery, 2 * time.Minute, 4 * time.Minute}

// The labels of fanin_reconcile_loops_total.
const (
	ReconcileUnwatchedCode = "unwatched"
	ReconcileNoTimersCode  = "no_timers"
	ReconcileNoGateCode    = "no_gate"
	// The bound codes of the WD-25 drivers.
	ReconcileNoRunCode      = "no_run"
	ReconcilePostMergeCode  = string(model.TaskPostMerge)
	ReconcileMergeErrorCode = "merge_error"
)

// ReconcileLoopDetail is the detail of the move to the owner; the reason code and the repair count follow.
const ReconcileLoopDetail = "reconcile loop: repair %q ran %d times without effect"

// ReconcileReviewDetail is the detail of the move to the owner when the repaired gate wait is a failed review; the
// failure count and the head follow.
const ReconcileReviewDetail = "fanin review failed %d times on head %s and its retry did not run; review it by hand or post %s on the head"

// repairCodes maps a repair reason to its metric label.
var repairCodes = map[string]string{
	ReconcileUnwatched:  ReconcileUnwatchedCode,
	ReconcileNoTimers:   ReconcileNoTimersCode,
	ReconcileNoGate:     ReconcileNoGateCode,
	ReconcileNoRun:      ReconcileNoRunCode,
	ReconcilePostMerge:  ReconcilePostMergeCode,
	ReconcileMergeError: ReconcileMergeErrorCode,
}

// repairStep is what the pass does about one repeated gap.
type repairStep int

const (
	repairNow repairStep = iota
	repairWait
	repairEscalate
)

// stepOf decides the next step for reason on task id: repair, wait out the backoff or escalate.
func (s *Reconciler) stepOf(id model.TaskID, reason string) repairStep {
	i := slices.IndexFunc(s.repairs[id], func(r store.Repair) bool { return r.Reason == reason })
	if i < 0 {
		return repairNow
	}
	r := s.repairs[id][i]
	if r.Looped || s.d.Clock.Now().Before(r.At.Add(ReconcileBackoff[min(r.N, ReconcileMaxRepairs)-1])) {
		return repairWait
	}
	if r.N >= ReconcileMaxRepairs {
		return repairEscalate
	}
	return repairNow
}

// countRepair counts one more repair of reason on task id at the current time.
func (s *Reconciler) countRepair(id model.TaskID, reason string) {
	s.markRepair(id, reason, func(r *store.Repair) { r.N++; r.At = s.d.Clock.Now() })
}

func (s *Reconciler) markRepair(id model.TaskID, reason string, set func(*store.Repair)) {
	reps := slices.Clone(s.repairs[id])
	i := slices.IndexFunc(reps, func(r store.Repair) bool { return r.Reason == reason })
	if i < 0 {
		reps = append(reps, store.Repair{Reason: reason})
		i = len(reps) - 1
	}
	set(&reps[i])
	s.repairs[id] = reps
}

// resetRepairs restarts the repair counts of the task ev belongs to when ev is a real event of it: not the pass's
// own, and not one it caused in escalating (SCENARIOS WD-16).
func (s *Reconciler) resetRepairs(ev model.Event) {
	if ev.TaskID == "" || ev.Type == model.EventReconciled || ev.Type == model.EventReconcileLoop ||
		ev.Type == model.EventUndriven || ev.Type == model.EventDriven || ev.Seq <= s.quiet[ev.TaskID] {
		return
	}
	delete(s.repairs, ev.TaskID)
}

// gateRepair reports whether the pass repairs reason on task t now; a repeated gap waits out its backoff, and
// after ReconcileMaxRepairs repairs asks the owner instead.
func (s *Reconciler) gateRepair(ctx context.Context, p config.Project, t model.Task, runs []model.Run, reason string) (bool, error) {
	switch s.stepOf(t.ID, reason) {
	case repairWait:
		return false, nil
	case repairEscalate:
		return false, s.escalateLoop(ctx, p, t, runs, reason)
	}
	s.countRepair(t.ID, reason)
	return true, nil
}

// escalateLoop records reconcile_loop and moves task t to the owner with one stuck question; with no run to
// stand on it only logs.
func (s *Reconciler) escalateLoop(ctx context.Context, p config.Project, t model.Task, runs []model.Run, reason string) error {
	code := repairCodes[reason]
	if len(runs) == 0 {
		s.logFor(p.Name, t.ID, "").ErrorContext(ctx, "sched: reconcile loop on a task without a run; resume it", "reason", code)
		s.markRepair(t.ID, reason, func(r *store.Repair) { r.Looped = true })
		return nil
	}
	run := runs[len(runs)-1]
	n := s.repairs[t.ID][slices.IndexFunc(s.repairs[t.ID], func(r store.Repair) bool { return r.Reason == reason })].N
	err := s.host.askOwnerWith(ctx, p, run, model.StopWorker, func(ctx context.Context, tx *store.Tx) (string, error) {
		detail := fmt.Sprintf(ReconcileLoopDetail, code, n)
		if f := s.host.reviewFailsOf(t.ID); reason == ReconcileNoGate && f.n > 0 {
			detail = fmt.Sprintf(ReconcileReviewDetail, f.n, f.head, gate.ReviewContext)
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReconcileLoop, Project: p.Name, TaskID: t.ID,
			RunID: run.ID, Detail: detail})
		return detail, err
	})
	if err != nil {
		return fmt.Errorf("sched: escalate the reconcile loop %q of %s: %w", code, t.ID, err)
	}
	seq, err := s.d.Store.LastEventSeq(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the event cursor after the reconcile loop of %s: %w", t.ID, err)
	}
	s.quiet[t.ID] = seq
	s.markRepair(t.ID, reason, func(r *store.Repair) { r.Looped = true })
	s.d.Stats.ReconcileLoop(code)
	s.logFor(p.Name, t.ID, run.ID).WarnContext(ctx, "sched: reconcile loop escalated", "reason", code, "repairs", n)
	return nil
}

// gateStranded reports whether gating task t waits on a gate that nothing reads again: no turn, held merge or
// leased work (a check, merge or review) runs and no gate timer is armed.
func (s *Reconciler) gateStranded(t model.Task, timers []store.Timer, leased bool) bool {
	if _, waits := s.host.gateStates()[t.ID]; !waits {
		return false
	}
	return s.idleGating(t, timers, leased)
}

// idleGating reports whether gating task t has nothing in flight: no turn, held merge, leased work or gate timer.
func (s *Reconciler) idleGating(t model.Task, timers []store.Timer, leased bool) bool {
	if _, held := s.host.heldMerges()[t.ID]; held || t.State != model.TaskGating || s.host.busyTurns()[t.ID] != turnIdle || leased {
		return false
	}
	return !slices.ContainsFunc(timers, func(tm store.Timer) bool { return gateTimer(tm.Kind) })
}

// paneGone reports whether the observed pane of run id is gone and its stream ended.
func (s *Reconciler) paneGone(id model.RunID) bool {
	w := s.host.watchOf(id)
	return w != nil && !w.streaming && w.last.Type == runtime.RunEventGone
}

// driveNoRun hands a gone pane over, requeues after an ended run, or asks the owner on a spent budget (WD-25).
func (s *Reconciler) driveNoRun(ctx context.Context, p config.Project, t model.Task, runs []model.Run, live model.Run) error {
	if ok, err := s.gateRepair(ctx, p, t, runs, ReconcileNoRun); err != nil || !ok {
		return err
	}
	if live.ID != "" {
		if err := s.recordReconciled(ctx, p, t.ID, live.ID, ReconcileNoRun, nil); err != nil {
			return err
		}
		return s.host.handOver(ctx, p, live, ReconcileNoRun, model.RolloverLost, model.TaskNeedsOwner)
	}
	var last model.Run
	if len(runs) > 0 {
		last = runs[len(runs)-1]
	}
	if limit := p.Budgets.MaxRunsPerTask; len(runs) >= limit && last.ID != "" {
		return s.host.toOwner(ctx, p, last, model.TaskNeedsOwner, model.StopBudget, fmt.Sprintf("%s%s: %s; %s", BlockedDetail,
			last.Worker.Agent, ReconcileNoRun, runsUsed(len(runs), limit)))
	}
	return s.recordReconciled(ctx, p, t.ID, last.ID, ReconcileNoRun, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, t.ID, model.TaskQueued, ReconcileNoRun); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: p.Name, TaskID: t.ID,
			RunID: last.ID, Detail: ReconcileNoRun})
		return err
	})
}

// drivePostMerge reads the PR of post_merge task t off the loop; postMergeRead applies the answer.
func (s *Reconciler) drivePostMerge(ctx context.Context, p config.Project, t model.Task, runs []model.Run) error {
	if s.stepOf(t.ID, ReconcilePostMerge) == repairWait {
		return nil
	}
	run, pr, ok := mergePR(t, runs)
	if !ok || s.d.Gates == nil {
		return s.postMergeRead(ctx, p, t.ID, forge.PR{State: forge.StateMerged}, nil)
	}
	s.prReading[t.ID] = true
	log := s.logFor(p.Name, t.ID, run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		r, target, err := s.d.Gates.For(ctx, p, pr)
		var got forge.PR
		if err == nil {
			got, err = r.PR(ctx, target.Repo, target.Number)
		}
		s.host.post(ctx, func(ctx context.Context) {
			delete(s.prReading, t.ID)
			if ctx.Err() != nil {
				return
			}
			before, had := s.repairs[t.ID]
			if err := s.postMergeRead(ctx, p, t.ID, got, err); err != nil {
				if had {
					s.repairs[t.ID] = before
				} else {
					delete(s.repairs, t.ID)
				}
				s.host.fail(ctx, fmt.Errorf("sched: reconcile task %s: %w", t.ID, err))
			}
		})
	})
	return nil
}

// postMergeRead finishes a merged PR's task, gates an unmerged one again and leaves an unreadable one alone.
func (s *Reconciler) postMergeRead(ctx context.Context, p config.Project, id model.TaskID, pr forge.PR, readErr error) error {
	t, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	if t.State != model.TaskPostMerge || s.inFlight(id, model.LeaseMerge) {
		return nil
	}
	if readErr != nil {
		s.logFor(p.Name, id, "").ErrorContext(ctx, reconcilePRUnread, "err", readErr)
		return nil
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	if ok, err := s.gateRepair(ctx, p, t, runs, ReconcilePostMerge); err != nil || !ok {
		return err
	}
	run, num, ok := mergePR(t, runs)
	if pr.State == forge.StateMerged || !ok {
		if err := s.recordReconciled(ctx, p, id, run.ID, ReconcilePostMerge, nil); err != nil {
			return err
		}
		return s.resumePostMerge(ctx, p, t)
	}
	err = s.recordReconciled(ctx, p, id, run.ID, ReconcilePostMerge, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, id, model.TaskGating, ReconcilePostMerge)
	})
	if err != nil {
		return err
	}
	return s.host.gateTurn(ctx, p, run, num)
}

// driveMergeError reads the gate again after a merge error; the owner's go stands, so green merges.
func (s *Reconciler) driveMergeError(ctx context.Context, p config.Project, t model.Task, runs []model.Run) error {
	if ok, err := s.gateRepair(ctx, p, t, runs, ReconcileMergeError); err != nil || !ok {
		return err
	}
	run, pr, ok := gatedPR(t, runs)
	if !ok {
		delete(s.host.mergeErrs(), t.ID)
		if err := s.recordReconciled(ctx, p, t.ID, "", ReconcileMergeError, nil); err != nil {
			return err
		}
		return s.host.ungated(ctx, p, t, runs)
	}
	if err := s.recordReconciled(ctx, p, t.ID, run.ID, ReconcileMergeError, nil); err != nil {
		return err
	}
	s.host.goAgains()[t.ID] = true
	return s.host.gateTurn(ctx, p, run, pr)
}

// reconcileBy has the reconciliation pass run no later than at and returns at, so the retry of a failed step repairs
// the gap the failure left (SCENARIOS RP-15).
func (s *Reconciler) reconcileBy(at time.Time) time.Time {
	if at.Before(s.reconcileAt) {
		s.reconcileAt = at
	}
	return at
}

// RepairRefusedLog is logged when a repair's lease is refused; the next pass tries again (SCENARIOS RP-43).
const RepairRefusedLog = "sched: reconcile repair refused its lease, tried again next pass"

// errRepairRefused ends the repairs of one task whose lease was refused; the pass goes on with the next task.
var errRepairRefused = errors.New("sched: reconcile repair lease refused")

// leaseRefused reports whether err is a lease the drain or the store refused, not a failure.
func leaseRefused(err error) bool {
	return errors.Is(err, drain.ErrDraining) || errors.Is(err, store.ErrLeaseHeld)
}

// reconcileTask closes the timers task no longer needs and gives it back the driver it lacks.
func (s *Reconciler) reconcileTask(ctx context.Context, p config.Project, t model.Task, runs []model.Run,
	timers []store.Timer, asked, leased bool) error {
	before, had := s.repairs[t.ID]
	err := s.reconcileGaps(ctx, p, t, runs, timers, asked, leased)
	if err != nil && had {
		s.repairs[t.ID] = before
	} else if err != nil {
		delete(s.repairs, t.ID)
	}
	if errors.Is(err, errRepairRefused) {
		s.logFor(p.Name, t.ID, "").InfoContext(ctx, RepairRefusedLog)
		return nil
	}
	return err
}

// missingRunTimers lists the stall and timeout timers a working or stalled run of a running task lacks.
func missingRunTimers(t model.Task, run model.Run, timers []store.Timer) []string {
	if t.State != model.TaskRunning || (run.State != model.RunWorking && run.State != model.RunStalled) {
		return nil
	}
	var missing []string
	for _, kind := range runTimers {
		if !slices.ContainsFunc(timers, func(tm store.Timer) bool { return tm.Kind == kind }) {
			missing = append(missing, kind)
		}
	}
	return missing
}

// repairTimers arms the stall and timeout timers a working run lacks.
func (s *Reconciler) repairTimers(ctx context.Context, p config.Project, t model.Task, runs []model.Run, g gaps) error {
	if ok, err := s.gateRepair(ctx, p, t, runs, ReconcileNoTimers); err != nil || !ok {
		return err
	}
	now := s.d.Clock.Now()
	return s.recordReconciled(ctx, p, t.ID, g.run.ID, ReconcileNoTimers, func(ctx context.Context, tx *store.Tx) error {
		return armTimers(ctx, tx, p, t.ID, now, g.missing...)
	})
}

// repairNoGate reads the gate of a gate wait without a gate read again, or arms its retry when no PR is named.
func (s *Reconciler) repairNoGate(ctx context.Context, p config.Project, t model.Task, runs []model.Run, g gaps) error {
	if ok, err := s.gateRepair(ctx, p, t, runs, ReconcileNoGate); err != nil || !ok {
		return err
	}
	if run, pr, ok := gatedPR(t, runs); ok {
		if err := s.host.gateTurn(ctx, p, run, pr); err != nil {
			if leaseRefused(err) {
				return errRepairRefused
			}
			return err
		}
		return s.recordReconciled(ctx, p, t.ID, run.ID, ReconcileNoGate, nil)
	}
	due := s.d.Clock.Now()
	return s.recordReconciled(ctx, p, t.ID, g.run.ID, ReconcileNoGate, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: t.ID, Kind: gate.TimerRetry, DueAt: due})
		return err
	})
}
