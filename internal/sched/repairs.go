package sched

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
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
)

// ReconcileLoopDetail is the detail of the move to the owner; the reason code and the repair count follow.
const ReconcileLoopDetail = "reconcile loop: repair %q ran %d times without effect"

// repairCodes maps a repair reason to its metric label.
var repairCodes = map[string]string{
	ReconcileUnwatched: ReconcileUnwatchedCode,
	ReconcileNoTimers:  ReconcileNoTimersCode,
	ReconcileNoGate:    ReconcileNoGateCode,
}

// repairStep is what the pass does about one repeated gap.
type repairStep int

const (
	repairNow repairStep = iota
	repairWait
	repairEscalate
)

// stepOf decides the next step for reason on task id: repair, wait out the backoff or escalate.
func (s *Scheduler) stepOf(id model.TaskID, reason string) repairStep {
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
func (s *Scheduler) countRepair(id model.TaskID, reason string) {
	s.markRepair(id, reason, func(r *store.Repair) { r.N++; r.At = s.d.Clock.Now() })
}

func (s *Scheduler) markRepair(id model.TaskID, reason string, set func(*store.Repair)) {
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
func (s *Scheduler) resetRepairs(ev model.Event) {
	if ev.TaskID == "" || ev.Type == model.EventReconciled || ev.Type == model.EventReconcileLoop || ev.Seq <= s.quiet[ev.TaskID] {
		return
	}
	delete(s.repairs, ev.TaskID)
}

// gateRepair reports whether the pass repairs reason on task t now; a repeated gap waits out its backoff, and
// after ReconcileMaxRepairs repairs asks the owner instead.
func (s *Scheduler) gateRepair(ctx context.Context, p config.Project, t model.Task, runs []model.Run, reason string) (bool, error) {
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
func (s *Scheduler) escalateLoop(ctx context.Context, p config.Project, t model.Task, runs []model.Run, reason string) error {
	code := repairCodes[reason]
	if len(runs) == 0 {
		s.logFor(p.Name, t.ID, "").ErrorContext(ctx, "sched: reconcile loop on a task without a run; resume it", "reason", code)
		s.markRepair(t.ID, reason, func(r *store.Repair) { r.Looped = true })
		return nil
	}
	run := runs[len(runs)-1]
	n := s.repairs[t.ID][slices.IndexFunc(s.repairs[t.ID], func(r store.Repair) bool { return r.Reason == reason })].N
	err := s.askOwnerWith(ctx, p, run, func(ctx context.Context, tx *store.Tx) (string, error) {
		detail := fmt.Sprintf(ReconcileLoopDetail, code, n)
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
