package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// driverInput is what driverOf reads of one open task.
type driverInput struct {
	state model.TaskState
	// run is the task's live newest run, the zero value when it has none; paneGone marks its pane gone.
	run model.Run
	// timers counts the task's armed timers that drive it: not the state_budget watchdog, not the stale ones.
	timers int
	// repairing marks a WD-16 repair waiting out its backoff; leased background work in flight.
	asked, leased, repairing, paneGone bool
	// agentWorks marks a run whose agent is seen at work, also after the run counts as reported.
	agentWorks bool
	// mergeHeld marks a gating task whose merge a hold stops, ready a green verdict waiting for the go, afterOpen a
	// queued task with an open after task.
	mergeHeld, ready, afterOpen bool
	// waits is DriverVerify or DriverDrain while fanind itself keeps the task waiting.
	waits model.DriverKind
}

// ownerStates are the states the owner holds a task in.
var ownerStates = []model.TaskState{model.TaskNeedsOwner, model.TaskPaused, model.TaskFailed}

// driverOf names the first driver of a task in model.DriverKind order; empty when nothing drives it (SCENARIOS WD-30).
func driverOf(in driverInput) model.DriverKind {
	switch {
	case in.asked:
		return model.DriverQuestion
	case slices.Contains(ownerStates, in.state):
		return model.DriverOwner
	case in.leased:
		return model.DriverLease
	case in.waits != "":
		return in.waits
	case (liveWorker(in.run) || in.agentWorks) && !in.paneGone:
		return model.DriverRun
	case in.timers > 0 || in.repairing:
		return model.DriverTimer
	case in.state == model.TaskGating && in.mergeHeld:
		return model.DriverHold
	case in.state == model.TaskGating && in.ready:
		return model.DriverGo
	case in.state == model.TaskQueued && in.afterOpen:
		return model.DriverDependency
	case in.state == model.TaskQueued:
		return model.DriverQueue
	case in.state == model.TaskBacklog:
		return model.DriverBacklog
	}
	return ""
}

// liveWorker reports whether run's worker is starting, working or stalled.
func liveWorker(run model.Run) bool {
	return run.State == model.RunStarting || run.State == model.RunWorking || run.State == model.RunStalled
}

// UndrivenPasses is how many passes in a row find an open task without a driver before it is flagged (SCENARIOS WD-30).
const UndrivenPasses = 2

// The details of the undriven and driven events.
const (
	UndrivenDetail = "no driver on %d passes: %s task, run %s %s"
	// UndrivenLateDetail follows UndrivenDetail when the reported run has a late done_pr nothing acts on.
	UndrivenLateDetail = ", its late done_pr #%d not acted on"
	DrivenDetail       = "driver back: "
	// UndrivenParkReason is why an undriven task's PR is parked (SCENARIOS WD-30).
	UndrivenParkReason = "no driver: the owner confirms its repair"
)

// undrivenState is the pass's view of the undriven episodes: passes counts the passes in a row each task had no
// driver, flagged marks an open episode; loaded is set once the episodes were read from the store.
type undrivenState struct {
	passes  map[model.TaskID]int
	flagged map[model.TaskID]bool
	loaded  bool
}

// mark records an undriven or driven event of the store in the episodes.
func (u *undrivenState) mark(ev model.Event) {
	if u.flagged == nil {
		u.flagged = map[model.TaskID]bool{}
	}
	switch ev.Type {
	case model.EventUndriven:
		u.flagged[ev.TaskID] = true
	case model.EventDriven:
		delete(u.flagged, ev.TaskID)
		delete(u.passes, ev.TaskID)
	}
}

// keep drops the episodes of the tasks that are no longer open.
func (u *undrivenState) keep(open map[model.TaskID]bool) {
	for id := range u.passes {
		if !open[id] {
			delete(u.passes, id)
		}
	}
	for id := range u.flagged {
		if !open[id] {
			delete(u.flagged, id)
		}
	}
}

// loadUndriven reads the open episodes of the open tasks once, so a restart flags no task again.
func (s *Reconciler) loadUndriven(ctx context.Context, tasks []model.Task) error {
	if s.undriven.loaded {
		return nil
	}
	ids := make([]model.TaskID, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	us, err := s.d.Store.LatestEventsOf(ctx, model.EventUndriven, ids)
	if err != nil {
		return fmt.Errorf("sched: reconcile: read the undriven events: %w", err)
	}
	ds, err := s.d.Store.LatestEventsOf(ctx, model.EventDriven, ids)
	if err != nil {
		return fmt.Errorf("sched: reconcile: read the driven events: %w", err)
	}
	for id, u := range us {
		d, dok := ds[id]
		if model.UndrivenOpen(u, true, d, dok) {
			s.undriven.mark(u)
		}
	}
	s.undriven.loaded = true
	return nil
}

// driverInputOf builds the driver input of open task t from the pass's view.
func (s *Reconciler) driverInputOf(t model.Task, pr progress, asked bool) driverInput {
	runs := pr.runs[t.ID]
	picking := s.host.isPicking(t.ID)
	_, held := s.host.heldMerges()[t.ID]
	in := driverInput{state: t.State, asked: asked, mergeHeld: held, ready: s.host.hasVerdictHead(t.ID),
		leased: pr.leased[t.ID] || picking || s.host.busyTurns()[t.ID] != turnIdle || s.prReading[t.ID] || s.saving[t.ID] ||
			s.host.catchingUpOn(t.ID) || s.host.headStepping(t.ID) || s.host.logAwaited(t.ID),
		afterOpen: slices.ContainsFunc(t.After, func(id model.TaskID) bool { return pr.open[id] })}
	if len(runs) > 0 && !runs[len(runs)-1].State.Terminal() {
		in.run = runs[len(runs)-1]
		in.paneGone = s.paneGone(in.run.ID)
		in.agentWorks = s.host.watchOf(in.run.ID).working()
	}
	in.waits = s.host.waitDriver(t, runs)
	if in.waits == model.DriverDrain && s.undriven.flagged[t.ID] {
		in.waits = "" // a task already stuck stays flagged through a drain
	}
	stale := s.gapsOf(t, runs, pr.timers[t.ID], asked, pr.leased[t.ID]).stale
	for _, tm := range pr.armed[t.ID] {
		if tm.Kind != TimerStateBudget && !slices.ContainsFunc(stale, func(x store.Timer) bool { return x.ID == tm.ID }) {
			in.timers++
		}
	}
	now := s.d.Clock.Now()
	in.repairing = slices.ContainsFunc(s.repairs[t.ID], func(r store.Repair) bool {
		return !r.Looped && r.N > 0 && now.Before(r.At.Add(ReconcileBackoff[min(r.N, ReconcileMaxRepairs)-1]))
	})
	return in
}

// reconcileDriven repairs the gaps of open task t, then checks that it has a driver.
func (s *Reconciler) reconcileDriven(ctx context.Context, p config.Project, t model.Task, pr progress, asked bool) error {
	counted := s.driverless
	if err := s.reconcileTask(ctx, p, t, pr.runs[t.ID], pr.timers[t.ID], asked, pr.leased[t.ID]); err != nil {
		return err
	}
	return s.checkDriver(ctx, p, t, pr, asked, s.driverless > counted)
}

// checkDriver looks for the driver of open task t after its repairs: a task without one counts as driverless
// unless counted already, and on the second pass in a row gets its one undriven event; a flagged task that has a
// driver again gets its driven event (SCENARIOS WD-30).
func (s *Reconciler) checkDriver(ctx context.Context, p config.Project, t model.Task, pr progress, asked, counted bool) error {
	kind := driverOf(s.driverInputOf(t, pr, asked))
	if kind != "" {
		delete(s.undriven.passes, t.ID)
		if !s.undriven.flagged[t.ID] {
			return nil
		}
		return s.appendDriven(ctx, p, t.ID, kind)
	}
	if !counted {
		s.driverless++
	}
	if s.undriven.passes == nil {
		s.undriven.passes = map[model.TaskID]int{}
	}
	s.undriven.passes[t.ID]++
	if s.undriven.passes[t.ID] < UndrivenPasses || s.undriven.flagged[t.ID] {
		return nil
	}
	return s.flagUndriven(ctx, p, t, pr.runs[t.ID])
}

// flagUndriven appends the undriven event of task t with the repair the owner may confirm.
func (s *Reconciler) flagUndriven(ctx context.Context, p config.Project, t model.Task, runs []model.Run) error {
	var run model.Run
	if len(runs) > 0 {
		run = runs[len(runs)-1]
	}
	repair, late, err := s.repairOf(ctx, t, run)
	if err != nil {
		return err
	}
	detail := fmt.Sprintf(UndrivenDetail, s.undriven.passes[t.ID], t.State, cmp.Or(string(run.ID), "none"),
		cmp.Or(string(run.State), "-"))
	if late > 0 {
		detail += fmt.Sprintf(UndrivenLateDetail, late)
	}
	attrs := model.Attrs{model.AttrRepair: string(repair), model.AttrTaskState: string(t.State)}
	if run.ID != "" {
		attrs[model.AttrRunState] = string(run.State)
	}
	err = s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: p.Name, TaskID: t.ID, RunID: run.ID,
			Detail: detail, Attrs: attrs})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: flag task %s undriven: %w", t.ID, err)
	}
	s.undriven.mark(model.Event{Type: model.EventUndriven, TaskID: t.ID})
	s.logFor(p.Name, t.ID, run.ID).WarnContext(ctx, "sched: task has no driver; the owner confirms its repair",
		"repair", repair, "detail", detail)
	return nil
}

// appendDriven ends the undriven episode of task id: kind drives it again.
func (s *Reconciler) appendDriven(ctx context.Context, p config.Project, id model.TaskID, kind model.DriverKind) error {
	err := s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDriven, Project: p.Name, TaskID: id,
			Detail: DrivenDetail + string(kind), Attrs: model.Attrs{model.AttrDriver: string(kind)}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: mark task %s driven: %w", id, err)
	}
	s.undriven.mark(model.Event{Type: model.EventDriven, TaskID: id})
	return nil
}

// repairOf is the repair of undriven task t whose newest run is run: take the late done_pr of a reported run of a
// running task, gate a reported done_pr again, else resume; late is the PR of a late done_pr.
func (s *Reconciler) repairOf(ctx context.Context, t model.Task, run model.Run) (model.UndrivenRepair, int, error) {
	if run.State != model.RunReported {
		return model.RepairResume, 0, nil
	}
	if t.State == model.TaskRunning {
		late, err := s.host.lateOfReport(ctx, run)
		if err != nil {
			return "", 0, err
		}
		if late.kind == model.ResultDonePR && late.pr > 0 {
			return model.RepairTakeReport, late.pr, nil
		}
	}
	if run.Result != nil && run.Result.Kind == model.ResultDonePR && run.Result.PR > 0 {
		return model.RepairRetryGate, 0, nil
	}
	return model.RepairResume, 0, nil
}

// working reports whether the newest status of w's agent is at work; an unread or lost status is none.
func (w *watch) working() bool {
	if w == nil || !w.seen || w.unknown || !w.streaming {
		return false
	}
	switch w.last.Type {
	case runtime.RunEventWorking, runtime.RunEventAnsweredInPane, runtime.RunEventBackground:
		return true
	}
	return false
}
