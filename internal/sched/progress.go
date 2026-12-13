package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ReconcileEvery is how often the reconciliation pass checks that every open task has a driver (SCENARIOS WD-8).
const ReconcileEvery = 60 * time.Second

// The reasons of a reconciled event (SCENARIOS WD-8).
const (
	ReconcileUnwatched     = "live run not observed: observed again"
	ReconcileNoTimers      = "working run without its stall or timeout timer: armed again"
	ReconcileNoGate        = "gate wait without a gate read: gate read again"
	ReconcileNoQuestion    = "stopped task without an owner question: owner asked"
	ReconcileStaleQuestion = "owner question no longer needed: closed"
	// The three states without a driver the pass drives on (SCENARIOS WD-25).
	ReconcileNoRun      = "running task without a live run: handed over"
	ReconcilePostMerge  = "post_merge task without its merge: PR read again"
	ReconcileMergeError = "gating task idle after a merge error: gate read again"
	// The late results of a handed-over run (SCENARIOS WD-10); the run id and result kind follow.
	ReconcileLateAdopted    = "late result adopted: "
	ReconcileLateSuperseded = "late result superseded by a newer result, dropped: "
	ReconcileLateKept       = "late result kept, not adopted: "
	// ReconcileStaleTimer leads the reason of a disarmed timer; the timer's kind follows.
	ReconcileStaleTimer = "timer no longer needed: disarmed "
)

// The owner channel failures the pass logs; the next pass tries again.
const (
	reconcileAskFailed   = "sched: reconcile: cannot ask the owner about a stuck task; the next pass asks again"
	reconcileCloseFailed = "sched: reconcile: cannot close a stale stuck question; the next pass tries again"
	reconcilePRUnread    = "sched: reconcile: cannot read the PR of a post_merge task; the next pass reads again"
)

// runTimers are the timers a working run of a running task needs.
var runTimers = []string{TimerStall, TimerTimeout}

// progress is what the reconciliation pass read of the store.
type progress struct {
	tasks     []model.Task
	runs      map[model.TaskID][]model.Run
	timers    map[model.TaskID][]store.Timer
	questions []model.OwnerQuestion
	// leases are the stored activity leases, leased the tasks with a live one (SCENARIOS WD-9).
	leases []store.Lease
	leased map[model.TaskID]bool
}

// reconcileAll repairs every open task of a scheduled project that has no driver and closes the timers and
// questions no task needs, once per ReconcileEvery; it waits while store events are unread, at most
// ReconcileMaxDefer, then drains the events read so far and runs (SCENARIOS WD-8).
func (s *Scheduler) reconcileAll(ctx context.Context) error {
	now := s.d.Clock.Now()
	if now.Before(s.reconcileAt) {
		return nil
	}
	pr, err := s.readProgress(ctx)
	if err != nil {
		return err
	}
	seq, err := s.d.Store.LastEventSeq(ctx)
	if err != nil {
		return fmt.Errorf("sched: reconcile: read the event cursor: %w", err)
	}
	if run := seq == s.cursor; !run {
		if run, pr, err = s.deferReconcile(ctx, now, pr); !run {
			return err
		}
	}
	s.logDeferral(ctx, now)
	if err := s.reapWorkers(ctx); err != nil {
		return err
	}
	if err := s.expireLeases(ctx, pr.leases); err != nil {
		return err
	}
	s.driverless = 0
	open := map[model.TaskID]bool{}
	asked := map[model.TaskID]bool{}
	for _, q := range pr.questions {
		asked[q.TaskID] = true
	}
	for _, t := range pr.tasks {
		open[t.ID] = true
		p, ok := s.project(t.Project)
		if !ok {
			continue
		}
		if err := s.reconcileTask(ctx, p, t, pr.runs[t.ID], pr.timers[t.ID], asked[t.ID], pr.leased[t.ID]); err != nil {
			return fmt.Errorf("sched: reconcile task %s: %w", t.ID, err)
		}
	}
	for id := range s.repairs {
		if !open[id] {
			delete(s.repairs, id)
			delete(s.quiet, id)
		}
	}
	for id := range s.mergeErr {
		if !open[id] {
			delete(s.mergeErr, id)
		}
	}
	for id, timers := range pr.timers {
		if open[id] || len(timers) == 0 {
			continue
		}
		if p, ok := s.project(timers[0].Project); ok {
			if err := s.disarmStale(ctx, p, id, timers); err != nil {
				return fmt.Errorf("sched: reconcile task %s: %w", id, err)
			}
		}
	}
	if err := s.closeUnneeded(ctx, pr.questions); err != nil {
		return err
	}
	if err := s.liftOrphanOutages(ctx, pr); err != nil {
		return err
	}
	s.pollHeads(ctx, pr)
	s.d.Stats.SetNoDriver(s.driverless)
	s.reap(ctx)
	s.sampleRows(ctx)
	s.reconcileAt = now.Add(ReconcileEvery)
	return nil
}

// observeGates dates each gate episode when it is first seen and publishes the start of the oldest one (OB-11).
func (s *Scheduler) observeGates() {
	now := s.d.Clock.Now()
	for id := range s.gates {
		if _, ok := s.gateSince[id]; !ok {
			s.gateSince[id] = now
		}
	}
	var oldest time.Time
	for id, at := range s.gateSince {
		if _, ok := s.gates[id]; !ok {
			delete(s.gateSince, id)
			continue
		}
		if oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}
	}
	s.d.Stats.SetOldestGate(oldest, !oldest.IsZero())
}

// readProgress reads the open tasks, their runs, the armed timers and the open questions.
func (s *Scheduler) readProgress(ctx context.Context) (progress, error) {
	pr := progress{runs: map[model.TaskID][]model.Run{}, timers: map[model.TaskID][]store.Timer{},
		leased: map[model.TaskID]bool{}}
	var err error
	if pr.tasks, err = s.d.Store.OpenTasks(ctx); err != nil {
		return pr, fmt.Errorf("sched: reconcile: read the open tasks: %w", err)
	}
	var ids []model.TaskID
	for _, t := range pr.tasks {
		if _, ok := s.project(t.Project); ok {
			ids = append(ids, t.ID)
		}
	}
	if pr.runs, err = s.d.Store.RunsOf(ctx, ids); err != nil {
		return pr, fmt.Errorf("sched: reconcile: read the runs of %d tasks: %w", len(ids), err)
	}
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return pr, fmt.Errorf("sched: reconcile: read the armed timers: %w", err)
	}
	for _, t := range armed {
		if t.Kind != TimerCIHold && t.Kind != TimerBaseWatch && t.Kind != TimerReleaseHold && t.Kind != TimerAutoResume && t.Kind != TimerSpawnRetry && ownTimer(t.Kind) {
			pr.timers[t.TaskID] = append(pr.timers[t.TaskID], t)
		}
	}
	if pr.leases, err = s.d.Store.Leases(ctx); err != nil {
		return pr, fmt.Errorf("sched: reconcile: read the leases: %w", err)
	}
	now := s.d.Clock.Now()
	for _, l := range pr.leases {
		if !l.Expired(now) {
			pr.leased[l.TaskID] = true
		}
	}
	for k := range s.retries.pending {
		pr.leased[k.id] = true
	}
	if s.d.Owner != nil {
		if pr.questions, err = s.d.Store.OpenQuestions(ctx); err != nil {
			return pr, fmt.Errorf("sched: reconcile: read the open questions: %w", err)
		}
	}
	return pr, nil
}

// gaps is what the reconciliation pass finds wrong with one open task; the zero value means it has a driver.
type gaps struct {
	// run is the task's live latest run, the zero value when it has none.
	run model.Run
	// stale are the timers the task no longer needs, missing the stall and timeout timers its run lacks.
	stale   []store.Timer
	missing []string
	// unwatched marks a live run nobody observes, noGate a gate wait nothing reads.
	unwatched bool
	noGate    bool
	// unasked marks a stopped or queued task without an open question; the owner decides whether it is stuck.
	unasked bool
	// noRun, postMerge and mergeErr are the three gaps of SCENARIOS WD-25.
	noRun     bool
	postMerge bool
	mergeErr  bool
}

// gapsOf derives from task t's runs, its armed timers, whether it has an open question and whether a live lease
// covers background work of it what the pass repairs.
func (s *Scheduler) gapsOf(t model.Task, runs []model.Run, timers []store.Timer, asked, leased bool) gaps {
	var g gaps
	live := len(runs) > 0 && !runs[len(runs)-1].State.Terminal()
	if live {
		g.run = runs[len(runs)-1]
	}
	var kept []store.Timer
	for _, tm := range timers {
		gateKind := gateTimer(tm.Kind)
		switch {
		case gateKind && t.State != model.TaskGating && s.busy[t.ID] == turnIdle,
			!gateKind && (!live || (g.run.State == model.RunReported && tm.Kind != TimerHeadRetry)):
			g.stale = append(g.stale, tm)
		default:
			kept = append(kept, tm)
		}
	}
	g.unwatched = live && g.run.State != model.RunStarting && g.run.Worker.Pane != "" && s.watched[g.run.ID] == nil
	if live {
		g.missing = missingRunTimers(t, g.run, kept)
	}
	g.noGate = s.gateStranded(t, kept, leased)
	_, picking := s.picking[t.ID]
	g.noRun = t.State == model.TaskRunning && !picking && (!live || s.paneGone(g.run.ID))
	g.postMerge = t.State == model.TaskPostMerge && !leased && !s.prReading[t.ID]
	g.mergeErr = s.mergeErr[t.ID] && !g.noGate && s.idleGating(t, kept, leased)
	g.unasked = !asked && !s.saving[t.ID] && (t.State == model.TaskQueued || slices.Contains(stopStates, t.State))
	return g
}

// reconcileTask closes the timers task no longer needs and gives it back the driver it lacks.
func (s *Scheduler) reconcileTask(ctx context.Context, p config.Project, t model.Task, runs []model.Run,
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

// RepairRefusedLog is logged when a repair's lease is refused; the next pass tries again (SCENARIOS RP-43).
const RepairRefusedLog = "sched: reconcile repair refused its lease, tried again next pass"

// errRepairRefused ends the repairs of one task whose lease was refused; the pass goes on with the next task.
var errRepairRefused = errors.New("sched: reconcile repair lease refused")

// leaseRefused reports whether err is a lease the drain or the store refused, not a failure.
func leaseRefused(err error) bool {
	return errors.Is(err, drain.ErrDraining) || errors.Is(err, store.ErrLeaseHeld)
}

// reconcileGaps repairs the gaps of one task; a failed step leaves the repair counts as they were.
func (s *Scheduler) reconcileGaps(ctx context.Context, p config.Project, t model.Task, runs []model.Run,
	timers []store.Timer, asked, leased bool) error {
	if err := s.adoptLate(ctx, p, t, runs); err != nil {
		return err
	}
	g := s.gapsOf(t, runs, timers, asked, leased)
	if g.unwatched || g.noGate || len(g.missing) > 0 || g.noRun || g.postMerge || g.mergeErr {
		s.driverless++
	}
	if err := s.disarmStale(ctx, p, t.ID, g.stale); err != nil {
		return err
	}
	if err := s.askUnasked(ctx, p, t, g); err != nil {
		return err
	}
	if g.unwatched {
		if ok, err := s.gateRepair(ctx, p, t, runs, ReconcileUnwatched); err != nil || !ok {
			return err
		}
		if err := s.recordReconciled(ctx, p, t.ID, g.run.ID, ReconcileUnwatched, nil); err != nil {
			return err
		}
		s.watch(ctx, p.Name, g.run)
	}
	if len(g.missing) > 0 {
		if ok, err := s.gateRepair(ctx, p, t, runs, ReconcileNoTimers); err != nil || !ok {
			return err
		}
		now := s.d.Clock.Now()
		return s.recordReconciled(ctx, p, t.ID, g.run.ID, ReconcileNoTimers, func(ctx context.Context, tx *store.Tx) error {
			return armTimers(ctx, tx, p, t.ID, now, g.missing...)
		})
	}
	if g.noGate {
		if ok, err := s.gateRepair(ctx, p, t, runs, ReconcileNoGate); err != nil || !ok {
			return err
		}
		if run, pr, ok := gatedPR(runs); ok {
			if err := s.gateTurn(ctx, p, run, pr); err != nil {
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
	switch {
	case g.noRun:
		return s.driveNoRun(ctx, p, t, runs, g.run)
	case g.postMerge:
		return s.drivePostMerge(ctx, p, t, runs)
	case g.mergeErr:
		return s.driveMergeError(ctx, p, t, runs)
	}
	return nil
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

// disarmStale disarms timers, each with a reconciled event that names its kind.
func (s *Scheduler) disarmStale(ctx context.Context, p config.Project, id model.TaskID, timers []store.Timer) error {
	for _, tm := range timers {
		err := s.recordReconciled(ctx, p, id, "", ReconcileStaleTimer+tm.Kind, func(ctx context.Context, tx *store.Tx) error {
			return tx.DisarmTimer(ctx, tm.ID)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// closeUnneeded closes the stuck questions of the scheduled tasks that no longer need them; a failure is logged.
func (s *Scheduler) closeUnneeded(ctx context.Context, qs []model.OwnerQuestion) error {
	seen := map[model.TaskID]bool{}
	for _, q := range qs {
		p, ok := s.project(q.Project)
		if !ok || seen[q.TaskID] {
			continue
		}
		seen[q.TaskID] = true
		closed, err := s.d.Owner.CloseStale(ctx, q.TaskID)
		if err != nil {
			s.logFor(p.Name, q.TaskID, "").ErrorContext(ctx, reconcileCloseFailed, "err", err)
			continue
		}
		if closed {
			if err := s.recordReconciled(ctx, p, q.TaskID, "", ReconcileStaleQuestion, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// recordReconciled appends a reconciled event with reason in one transaction with repair, if set.
func (s *Scheduler) recordReconciled(ctx context.Context, p config.Project, id model.TaskID, run model.RunID,
	reason string, repair func(context.Context, *store.Tx) error) error {
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if repair != nil {
			if err := repair(ctx, tx); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReconciled, Project: p.Name, TaskID: id, RunID: run,
			Detail: reason})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the reconciled %q of %s: %w", reason, id, err)
	}
	s.logFor(p.Name, id, run).InfoContext(ctx, "sched: reconciled", "reason", reason)
	return nil
}
