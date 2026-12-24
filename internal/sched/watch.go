package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// watch is what the loop knows of one live run's worker.
type watch struct {
	project string
	run     model.Run
	cancel  context.CancelFunc
	// seen is set by the first runtime event; last is the newest one.
	seen bool
	last runtime.RunEvent
	// unknown is set while the worker's status cannot be read (WD-3); unknownSince is when it was first lost.
	unknown      bool
	unknownSince time.Time
	// streaming is set while an observation runs; retryAt is when a lost one starts again, backoff the wait after it.
	streaming bool
	retryAt   time.Time
	backoff   time.Duration
	// asked is set once the owner was asked about this unknown stretch (WD-11).
	asked bool
	// activity is the newest runtime sign of work; bgSince is when own background work began to hold the worker.
	activity time.Time
	bgSince  time.Time
	// verifyAwaited is set when a stop waited on the run's verify; the next judged stop reads its outcome (AW-56).
	verifyAwaited bool
	// dialogAt is when the newest dialog event arrived.
	dialogAt time.Time
	// owed is the newest dialog or pane answer not yet handed to the owner channel.
	owed *runtime.RunEvent
	// hooked is set by the first heartbeat of the worker's agent hooks; the pane's quiet stall is then ignored.
	hooked bool
	// submitted is set once unsent input got the scheduler's Enter, until the worker works again (AW-44).
	submitted bool
	// hostDown is set while the run's host is not up; gen tells an observation from the ones before it (RH-31).
	hostDown bool
	gen      int
	// host is where the run lives; it never moves (LD-14).
	host string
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

// SpawnFailedDetail leads the detail of a run whose worker did not start.
const SpawnFailedDetail = model.DetailSpawnFailed

// started records the live worker and arms its timers, or fails the run; the pane of a run cancelled meanwhile
// is closed, and a stop by ctx changes nothing.
func (s *Scheduler) started(ctx context.Context, p config.Project, run model.Run, h runtime.RunHandle, err error) {
	delete(s.spawning, run.ID)
	attrs := s.startAttrs(run.ID)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		s.spawnFailed(ctx, p, run, err)
		return
	}
	delete(s.netDown, run.TaskID)
	run.Worker = model.Worker{Host: storedHost(p, run), Agent: h.Agent, Workspace: h.Workspace, Tab: h.Tab, Pane: h.Pane,
		Runtime: h.Runtime}
	now := s.d.Clock.Now()
	live, cancelled := false, false
	// The cursor is saved with it: a restart reads an early result's first event or the second, never both.
	err = s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.Run(ctx, run.ID)
		if err != nil {
			return err
		}
		cancelled = cur.State == model.RunCanceled
		if err := tx.SetRunWorker(ctx, run.ID, run.Worker); err != nil || cur.State != model.RunStarting {
			return err
		}
		live = true
		if err := tx.SetRunStateAttrs(ctx, run.ID, model.RunWorking, "", attrs); err != nil {
			return err
		}
		if err := reportAgain(ctx, tx, p.Name, cur, s.cursorOf(p.Name)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if err != nil {
		log.ErrorContext(ctx, "sched: cannot record the started worker; its status is unknown", "agent", h.Agent,
			"err", err)
		s.fail(ctx, err)
		return
	}
	if live {
		s.watch(ctx, p.Name, run)
	}
	if cancelled {
		s.closePane(ctx, p, run)
	}
}

// spawnFailed ends the run and its task failed (SCENARIOS SP-8), or pauses it env_broken when fanind could not set up
// the run's environment (VF-59); a run that already ended, as by a cancel, stays.
func (s *Scheduler) spawnFailed(ctx context.Context, p config.Project, run model.Run, cause error) {
	if errors.Is(cause, ErrRunEnv) {
		s.envBroken(ctx, p, run, cause)
		return
	}
	if runtime.IsRefLockError(cause) && s.requeueLocked(ctx, p, run, cause) {
		return
	}
	if errors.Is(cause, worktree.ErrBranchMissing) && s.startFresh(ctx, p, run) {
		return
	}
	network := runtime.IsNetworkError(cause) || errors.Is(cause, sshexec.ErrHostUnreachable)
	if network && s.retryNetwork(ctx, p, run, cause) {
		return
	}
	delete(s.netDown, run.TaskID)
	detail := fmt.Sprintf("%s%s: %v", SpawnFailedDetail, run.Worker.Agent, cause)
	s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: spawn failed", "agent", run.Worker.Agent,
		"err", cause)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if cur, err := tx.Run(ctx, run.ID); err != nil || cur.State.Terminal() {
			return err
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunFailed, detail); err != nil {
			return err
		}
		cause := model.StopWorker
		if network {
			cause = model.StopTransient
		}
		return tx.SetTaskStateCause(ctx, run.TaskID, model.TaskFailed, cause, detail)
	})
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: record the failed spawn of %s: %w", run.ID, err))
	}
}

// requeueLocked ends the run and queues its task again when the spawn met a git lock held outside fanind and no
// earlier run of the task did (SP-28); it reports whether it did.
func (s *Scheduler) requeueLocked(ctx context.Context, p config.Project, run model.Run, cause error) bool {
	detail := fmt.Sprintf("%s%s: %v", LockRequeueDetail, run.Worker.Agent, cause)
	events, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err))
		return false
	}
	if slices.ContainsFunc(events, func(e model.Event) bool { return strings.HasPrefix(e.Detail, LockRequeueDetail) }) {
		return false
	}
	requeued := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.Run(ctx, run.ID)
		if err != nil || cur.State.Terminal() {
			return err
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunFailed, detail); err != nil {
			return err
		}
		requeued = true
		return tx.SetTaskState(ctx, run.TaskID, model.TaskQueued, detail)
	})
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: record the requeued spawn of %s: %w", run.ID, err))
		return true
	}
	if requeued {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: spawn met a held git lock, task queued again",
			"agent", run.Worker.Agent, "err", cause)
	}
	return requeued
}

// end moves a queued task through running to done, or to failed, with detail.
func (s *Scheduler) end(ctx context.Context, task model.Task, detail string, failed bool) {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, detail); err != nil {
			return err
		}
		if failed {
			return tx.SetTaskStateCause(ctx, task.ID, model.TaskFailed, model.StopOther, detail)
		}
		return tx.SetTaskState(ctx, task.ID, model.TaskDone, detail)
	})
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: end task %s: %w", task.ID, err))
	}
}

// watch observes the run's worker until it is unwatched; an observation that cannot start or ends leaves the
// status unknown and is started again with a backoff (WD-11).
func (s *Scheduler) watch(ctx context.Context, project string, run model.Run) {
	p, _ := s.project(project)
	p, err := s.d.onHostOf(ctx, p, run.TaskID)
	if err != nil {
		s.fail(ctx, err)
	}
	w := &watch{project: project, run: run, host: runHost(p, run)}
	s.watched[run.ID] = w
	s.observe(ctx, w)
}

// onRunEvent applies one runtime event; working moves a stalled run back, stalled marks it and climbs the stall
// ladder unless the hooks send the heartbeat, idle climbs the silent-stop ladder, background starts the hold, a
// dialog asks the owner and a pane answer closes the question (AW-4, AW-5, AW-9, AW-10, AW-11, AW-23, AW-29, WA-3).
// While the host is not up no event is judged (RH-31).
func (s *Scheduler) onRunEvent(ctx context.Context, w *watch, ev runtime.RunEvent) {
	defer s.applied.Add(1)
	if s.watched[w.run.ID] != w {
		return
	}
	if s.watchDown(w) {
		s.park(w)
		return
	}
	now := s.d.Clock.Now()
	w.seen, w.last = true, ev
	var err error
	switch ev.Type {
	case runtime.RunEventWorking, runtime.RunEventAnsweredInPane:
		w.found()
		w.activity, w.bgSince, w.submitted = now, time.Time{}, false
		err = s.moveRun(ctx, w.run.ID, model.RunStalled, model.RunWorking, string(ev.Type), nil)
		if ev.Type == runtime.RunEventAnsweredInPane {
			w.owed = &ev
			err = errors.Join(err, s.payOwner(ctx, w))
		}
	case runtime.RunEventDialog:
		w.found()
		w.bgSince, w.owed, w.dialogAt = time.Time{}, &ev, now
		err = s.payOwner(ctx, w)
	case runtime.RunEventBackground:
		w.found()
		if w.bgSince.IsZero() {
			w.bgSince = now
		}
		if ev.Grew {
			w.activity = now
		}
	case runtime.RunEventStalled:
		w.found()
		if ev.Reason == runtime.StallBGShell {
			if w.bgSince.IsZero() {
				w.bgSince = now
			}
			err = s.moveRun(ctx, w.run.ID, model.RunWorking, model.RunStalled, StalledDetail+string(ev.Reason),
				model.Attrs{model.AttrReason: string(model.StallBGShell)})
			break
		}
		w.bgSince = time.Time{}
		if s.holdsOnQuota(w, ev) {
			if p, ok := s.project(w.project); ok {
				err = s.holdOnQuota(ctx, p, w, ev)
			}
			break
		}
		if !w.hooked && ev.Reason == runtime.StallQuiet {
			// A hook beat is telemetry and reaches onStoreEvent no more (SCENARIOS OB-16).
			if _, w.hooked, err = s.d.Store.LastSeen(ctx, w.run.ID, model.TelemetryHookProgress); err != nil {
				err = fmt.Errorf("sched: read the hook heartbeats of run %s: %w", w.run.ID, err)
				break
			}
		}
		if w.hooked && ev.Reason == runtime.StallQuiet {
			s.logFor(w.project, w.run.TaskID, w.run.ID).InfoContext(ctx,
				"sched: quiet pane ignored, the hooks send the heartbeat", "agent", w.run.Worker.Agent)
			break
		}
		why := stallWhy(ev.Reason)
		if p, ok := s.project(w.project); ok {
			id := w.run.ID
			stall := func(ctx context.Context) error {
				return s.stall(ctx, p, id, StalledDetail+string(ev.Reason), why, ev.Tail)
			}
			if !s.submitUnsent(ctx, p, w, ev, stall) {
				err = stall(ctx)
			}
		}
	case runtime.RunEventIdle:
		w.found()
		w.bgSince = time.Time{}
		if p, ok := s.project(w.project); ok && s.holdsOnQuota(w, ev) {
			err = s.quotaStop(ctx, p, w, ev)
		} else if ok {
			stop := func(ctx context.Context) error { return s.silentStop(ctx, p, w, ev) }
			if !s.submitUnsent(ctx, p, w, ev, stop) {
				err = stop(ctx)
			}
		}
	case runtime.RunEventUnreachable:
		s.lose(w)
		s.logFor(w.project, w.run.TaskID, w.run.ID).ErrorContext(ctx, "sched: worker status unknown",
			"agent", w.run.Worker.Agent, "err", ev.Err)
	default:
		w.found()
		w.bgSince = time.Time{}
	}
	if err != nil {
		s.fail(ctx, err)
	}
}

// heldInBackground reports whether the worker waits on its own background work begun less than BGFooterMax
// before now (WD-2, AW-29).
func (w *watch) heldInBackground(now time.Time) bool {
	held := w.last.Type == runtime.RunEventBackground ||
		(w.last.Type == runtime.RunEventStalled && w.last.Reason == runtime.StallBGShell)
	return held && !w.bgSince.IsZero() && now.Sub(w.bgSince) < BGFooterMax
}

// observeEnded marks the status unknown when the stream closed without the agent being gone.
func (s *Scheduler) observeEnded(w *watch) {
	defer s.applied.Add(1)
	if s.watched[w.run.ID] != w {
		return
	}
	w.streaming = false
	if w.last.Type != runtime.RunEventGone {
		s.lose(w)
	}
}

// moveRun moves the run from one state to another; a run in any other state is left alone.
func (s *Scheduler) moveRun(ctx context.Context, id model.RunID, from, to model.RunState, detail string,
	attrs model.Attrs) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, err := tx.Run(ctx, id)
		if err != nil || run.State != from {
			return err
		}
		return tx.SetRunStateAttrs(ctx, id, to, detail, attrs)
	})
	if err != nil {
		return fmt.Errorf("sched: move run %s to %s: %w", id, to, err)
	}
	return nil
}

func (s *Scheduler) unwatch(id model.RunID) {
	if w := s.watched[id]; w != nil {
		if w.cancel != nil {
			w.cancel()
		}
		delete(s.watched, id)
	}
}

func (s *Scheduler) unwatchAll() {
	for id := range s.watched {
		s.unwatch(id)
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// fromHooks reports whether a progress detail came from the worker's agent hooks (SCENARIOS AW-21, AW-22).
func fromHooks(detail string) bool {
	return detail == model.ProgressHook || detail == model.ProgressStopRefused
}

// LockRequeueDetail leads the detail of a run whose spawn met a git lock held outside fanind; its task is queued again once.
const LockRequeueDetail = "git lock busy: "

// stallWhys is the run attr of each runtime stall reason that is not quiet.
var stallWhys = map[runtime.StallReason]model.StallReason{
	runtime.StallUnsentInput: model.StallUnsentInput,
	runtime.StallUnacked:     model.StallUnacknowledged,
	runtime.StallPasteBroken: model.StallPasteBroken,
}

// stallWhy is the run attr of a runtime stall reason; any other reason is quiet.
func stallWhy(r runtime.StallReason) model.StallReason {
	if why, ok := stallWhys[r]; ok {
		return why
	}
	return model.StallQuiet
}
