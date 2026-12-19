package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtail"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// The steps of the nudge ladder, counted per run (SCENARIOS AW-10, AW-11).
const (
	// MaxFooterWaits is how often a silent stop held by a live background footer is awaited again.
	MaxFooterWaits = 3
	// StallNudges is how many stalls of a run get a nudge; the next stall hands the run over.
	StallNudges = 1
	// ContinueNudges and SecureNudges are how many NUDGE_CONTINUE and NUDGE_SECURE one run gets.
	ContinueNudges = 1
	SecureNudges   = 1
)

// The details the ladder leaves on a task or run.
const (
	BlockedDetail = "blocked "
	PausedDetail  = "paused "
	// TailNotKept and TailNotRead log a pane tail file that could not be written or read (SCENARIOS SQ-42).
	TailNotKept       = "sched: cannot keep the pane tail"
	TailNotRead       = "sched: cannot read the pane tail"
	NudgeFailedDetail = model.DetailNudgeFailed
	StalledDetail     = model.DetailStalled
	// MessageNotSubmitted names the cause of a message fanind typed into a pane that stayed unsent.
	MessageNotSubmitted = "message not submitted"
	// MessageUnacked names the cause of a message and its re-send the worker sent no beat after (AW-62).
	MessageUnacked = "message not acknowledged"
	// PasteBroken names the cause of a message that stood only partly in the worker's input box (AW-63).
	PasteBroken = "paste not collapsed"
	// NoStatus names the cause of a worker that stopped without a result.
	NoStatus        = "no status"
	unpushedNone    = "none"
	unpushedUnknown = "unknown"
)

// markStalled moves a working run to stalled and counts the stall; it reports whether the run moved.
func markStalled(ctx context.Context, tx *store.Tx, id model.RunID, detail string,
	why model.StallReason) (model.Run, bool, error) {
	run, err := tx.Run(ctx, id)
	if err != nil || run.State != model.RunWorking {
		return run, false, err
	}
	attrs := model.Attrs{model.AttrReason: string(why)}
	if err := tx.SetRunStateAttrs(ctx, id, model.RunStalled, detail, attrs); err != nil {
		return run, false, err
	}
	run.State = model.RunStalled
	run.Budget.Stalls++
	return run, true, tx.SetRunCounts(ctx, id, run.Budget)
}

// stall marks the run stalled with the worker's tail and climbs the stall ladder when it moved (AW-10).
func (s *Scheduler) stall(ctx context.Context, p config.Project, id model.RunID, detail string,
	why model.StallReason, tail string) error {
	var run model.Run
	moved := false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		run, moved, err = markStalled(ctx, tx, id, detail, why)
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: mark run %s stalled: %w", id, err)
	}
	s.keepTail(ctx, s.logFor(p.Name, run.TaskID, id), id, tail)
	if !moved {
		s.logFor(p.Name, run.TaskID, id).InfoContext(ctx, "sched: stall spared: run already stalled")
		return nil
	}
	return s.onStall(ctx, p, run, why)
}

// onStall nudges the first stall of a run; the next one hands the run over, or asks the owner once the task has
// used max_runs_per_task runs (AW-10).
func (s *Scheduler) onStall(ctx context.Context, p config.Project, run model.Run, why model.StallReason) error {
	run, ok, err := s.liveRun(ctx, run.TaskID, run.ID)
	if err != nil || !ok {
		return err
	}
	if why == model.StallPasteBroken {
		// More text pasted onto half a paste only adds to it: a fresh run takes over (AW-63).
		reason := fmt.Sprintf("%s: fanin's text stood only partly in the input box; tail: %s", PasteBroken,
			s.lastWords(ctx, run))
		return s.handOver(ctx, p, run, reason, model.RolloverStall, model.TaskNeedsOwner)
	}
	if run.Budget.Stalls <= StallNudges {
		return s.nudge(ctx, p, run, prompt.NudgeStall, nil)
	}
	reason := fmt.Sprintf("no progress for %s after the stall nudge; tail: %s", p.StallAfter.Std(),
		s.lastWords(ctx, run))
	switch why {
	case model.StallUnsentInput:
		reason = fmt.Sprintf("%s: fanin's text stayed in the input box after the Enter retries; tail: %s",
			MessageNotSubmitted, s.lastWords(ctx, run))
	case model.StallUnacknowledged:
		reason = fmt.Sprintf("%s: no heartbeat or tool call after fanin's message and its re-send; tail: %s",
			MessageUnacked, s.lastWords(ctx, run))
	}
	return s.handOver(ctx, p, run, reason, model.RolloverStall, model.TaskNeedsOwner)
}

// silentStop climbs the ladder of a worker that stopped without a result: a live footer is awaited again, then
// NUDGE_CONTINUE, then NUDGE_SECURE while commits may be unpushed, then the task waits for the owner (AW-11).
func (s *Scheduler) silentStop(ctx context.Context, p config.Project, w *watch, ev runtime.RunEvent) error {
	if s.holdsOnQuota(w, ev) {
		return s.quotaStop(ctx, p, w, ev)
	}
	log := s.logFor(p.Name, w.run.TaskID, w.run.ID)
	s.keepTail(ctx, log, w.run.ID, ev.Tail)
	run, ok, err := s.liveRun(ctx, w.run.TaskID, w.run.ID)
	if err != nil || !ok || run.State == model.RunReported {
		return err
	}
	if taken, err := s.takeStored(ctx, p, run); err != nil || taken {
		return err
	}
	log.InfoContext(ctx, "sched: worker stopped without a result", "agent", run.Worker.Agent,
		"last_words", ev.LastWords)
	if slices.Contains(s.d.Drain.Verifying(), string(run.ID)) {
		w.verifyAwaited = true
		return s.awaitFooter(ctx, p, run, false)
	}
	passed := false
	if w.verifyAwaited {
		w.verifyAwaited = false
		if passed, err = s.verifyPassed(ctx, run); err != nil {
			return err
		}
	}
	b := run.Budget
	switch {
	case ev.BGFooter && b.FooterWaits < MaxFooterWaits:
		return s.awaitFooter(ctx, p, run, true)
	case b.ContinueNudges < ContinueNudges && !passed:
		return s.nudge(ctx, p, run, prompt.NudgeContinue, func(b *model.Budget) { b.ContinueNudges++ })
	}
	h := handle(p.Name, run)
	tree, err := s.stallTreeOf(ctx, p, run)
	if err != nil {
		return err
	}
	s.goCounted(ctx, log, func(ctx context.Context) {
		sc := scan{err: ErrNoScan}
		if s.d.Unpushed != nil {
			sc.commits, sc.err = s.d.Unpushed.Unpushed(ctx, p, run.Branch)
		}
		sc.treeErr = s.treeIntact(ctx, tree)
		s.post(ctx, func(ctx context.Context) {
			if err := s.afterScan(ctx, p, h, ev, sc); err != nil {
				s.fail(ctx, err)
			}
		})
	})
	return nil
}

// verifyPassed reports whether the newest verify note of run is a pass: the worker's Stop hook found it green, so
// only an unpushed head is left to do (AW-56).
func (s *Scheduler) verifyPassed(ctx context.Context, run model.Run) (bool, error) {
	f, err := s.d.Store.RunDecisionFacts(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the verify outcome of %s: %w", run.ID, err)
	}
	return f.VerifyOutcome == model.VerifyOutcomePass, nil
}

// failText is what a logReader reads: the CI log digest and the lint findings; "" leaves a part out.
type failText struct{ Log, Lint string }

// logReader reads the failed log for a nudge off the loop's goroutine.
type logReader func(ctx context.Context) failText

// nudge counts the nudge with count, records worker_nudged and sends the text in the background; a nudge that
// cannot be delivered fails the run at once (AW-13).
func (s *Scheduler) nudge(ctx context.Context, p config.Project, run model.Run, name prompt.Name,
	count func(*model.Budget)) error {
	return s.nudgeWith(ctx, p, run, name, prompt.Vars{}, nil, count)
}

// nudgeWith is nudge with hint filled into the template.
func (s *Scheduler) nudgeWith(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
	failLog logReader, count func(*model.Budget), opts ...nudgeOpt) error {
	deferred, err := s.deferNudge(ctx, p, run, name, func(ctx context.Context) error {
		return s.nudgeWith(ctx, p, run, name, v, failLog, count, opts...)
	})
	if err != nil || deferred {
		return err
	}
	o := newPlan(opts)
	v.Repo, v.Base = p.Path, p.Base
	text, err := prompt.Render(name, v)
	if err != nil {
		return fmt.Errorf("sched: nudge run %s: %w", run.ID, err)
	}
	kind, err := nudgeKind(name)
	if err != nil {
		return fmt.Errorf("sched: nudge run %s: %w", run.ID, err)
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.Run(ctx, run.ID)
		if err != nil {
			return err
		}
		before := cur.Budget.FixRounds
		if count != nil {
			count(&cur.Budget)
		}
		if o.effort != "" {
			cur.Budget.Effort = o.effort
		}
		if count != nil || o.effort != "" {
			if err := tx.SetRunCounts(ctx, run.ID, cur.Budget); err != nil {
				return err
			}
		}
		phase, label := nudgePhase(name, before, cur.Budget.FixRounds, cur.Budget.Effort)
		if err := tx.BeginPhase(ctx, run.ID, phase, label); err != nil {
			return err
		}
		if err := o.record(ctx, tx, p, run); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: string(name), Attrs: model.Attrs{model.AttrKind: string(kind)}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the nudge of run %s: %w", run.ID, err)
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: nudging", "agent", run.Worker.Agent, "nudge", string(name))
	h := handle(p.Name, run)
	s.goCounted(ctx, log, func(ctx context.Context) {
		if failLog != nil {
			if tail := failLog(ctx); tail != (failText{}) {
				v.Log, v.Lint = tail.Log, tail.Lint
				if withLog, rerr := prompt.Render(name, v); rerr == nil {
					text = withLog
				}
			}
		}
		err := o.send(ctx, s.d.Runtime, log, h, text)
		s.post(ctx, func(ctx context.Context) {
			if err == nil || ctx.Err() != nil {
				return
			}
			if o.goneHandover && errors.Is(err, runtime.ErrTerminalGone) && s.nudgeGone(ctx, p, run, err, text) {
				return
			}
			s.nudgeLost(ctx, p, run, err)
		})
	})
	return nil
}

// toOwner moves the run's task to state with detail and disarms its timers; a pause also ends the run canceled,
// closes its pane, so the slot is free (AW-16), and saves its work (AW-51), else the worker's pane stays open. A
// move to needs_owner asks the owner's stuck question in the same transaction (OA-16).
func (s *Scheduler) toOwner(ctx context.Context, p config.Project, run model.Run, state model.TaskState,
	detail string) error {
	_, err := s.toOwnerWith(ctx, p, run, state, nil, fixedDetail(detail))
	return err
}

// toOwnerWith is toOwner whose detail build writes first in the move's transaction; it returns that detail.
func (s *Scheduler) toOwnerWith(ctx context.Context, p config.Project, run model.Run, state model.TaskState,
	attrs model.Attrs, build detailTx) (string, error) {
	return s.moveToOwner(ctx, p, run, state, attrs, build, false)
}

// parkKeeping pauses the run's task like toOwnerWith but keeps the reported run and its pane, so an answer gates
// the same PR again (SCENARIOS OC-29, OC-50); a paused task holds no slot.
func (s *Scheduler) parkKeeping(ctx context.Context, p config.Project, run model.Run, build detailTx) error {
	_, err := s.moveToOwner(ctx, p, run, model.TaskPaused, nil, build, true)
	return err
}

// moveToOwner is toOwnerWith; keep leaves a paused task's run and pane alone.
func (s *Scheduler) moveToOwner(ctx context.Context, p config.Project, run model.Run, state model.TaskState,
	attrs model.Attrs, build detailTx, keep bool) (string, error) {
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return "", err
	}
	var detail string
	move := func(ctx context.Context, tx *store.Tx) error {
		var err error
		if detail, err = build(ctx, tx); err != nil {
			return err
		}
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil {
			return err
		}
		if err := task.State.CanTransition(state); err != nil {
			return err
		}
		if err := tx.SetTaskStateAttrs(ctx, run.TaskID, state, detail, attrs); err != nil {
			return err
		}
		if state == model.TaskPaused && !keep {
			if err := endRun(ctx, tx, run.ID, detail); err != nil {
				return err
			}
		}
		return disarm(ctx, tx, timers)
	}
	if state == model.TaskNeedsOwner && s.d.Owner != nil {
		_, err = s.d.Owner.AskStuckWith(ctx, run.TaskID, move)
	} else {
		err = s.d.Store.Transition(ctx, move)
	}
	if err != nil {
		return "", fmt.Errorf("sched: move task %s to %s: %w", run.TaskID, state, err)
	}
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: "+detail, "agent", run.Worker.Agent)
	if state == model.TaskPaused && !keep && run.Worker.Pane != "" {
		s.closeSaving(ctx, p, run)
	}
	return detail, nil
}

// detailTx writes in tx what a move to the owner needs and returns the task's detail.
type detailTx func(ctx context.Context, tx *store.Tx) (string, error)

// fixedDetail is a detailTx that writes nothing and returns detail.
func fixedDetail(detail string) detailTx {
	return func(context.Context, *store.Tx) (string, error) { return detail, nil }
}

// endRun ends run id canceled with detail unless it has ended.
func endRun(ctx context.Context, tx *store.Tx, id model.RunID, detail string) error {
	cur, err := tx.Run(ctx, id)
	if err != nil || cur.State.Terminal() {
		return err
	}
	return tx.SetRunState(ctx, id, model.RunCanceled, detail)
}

// lastWords is the worker's last words from its newest event, cut to one field.
func (s *Scheduler) lastWords(ctx context.Context, run model.Run) string {
	if w := s.watched[run.ID]; w != nil && w.last.LastWords != "" {
		return model.CapField(w.last.LastWords)
	}
	return model.CapField(lastLines(s.readTail(ctx, run), 1))
}

// keepTail writes a non-empty pane tail to the tail file of run's directory, never to the store; a failed write is
// logged and the step goes on, since no decision reads the file (SCENARIOS SQ-41, SQ-42).
func (s *Scheduler) keepTail(ctx context.Context, log *slog.Logger, run model.RunID, tail string) {
	if tail == "" {
		return
	}
	if err := runtail.Write(s.d.Files.RunDir(run), tail); err != nil {
		log.WarnContext(ctx, TailNotKept, "err", err)
	}
}

// readTail is the tail file of run; an unreadable one is logged and read as empty (SCENARIOS SQ-41).
func (s *Scheduler) readTail(ctx context.Context, run model.Run) string {
	tail, err := runtail.Read(s.d.Files.RunDir(run.ID))
	if err != nil {
		s.d.Log.WarnContext(ctx, TailNotRead, "task_id", string(run.TaskID), "run_id", string(run.ID), "err", err)
	}
	return tail
}

// lastLines is the last n non-empty lines of text.
func lastLines(text string, n int) string { return model.LastLines(text, n) }

// secureNudge is the NUDGE_SECURE wording of the run's task: a PR task is asked to push and carry on (GH-19).
func (s *Scheduler) secureNudge(ctx context.Context, p config.Project, run model.Run) (prompt.Name, error) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return "", fmt.Errorf("sched: read task %s for its secure nudge: %w", run.TaskID, err)
	}
	if s.endsWithPR(p, task) {
		return prompt.NudgeSecurePR, nil
	}
	return prompt.NudgeSecure, nil
}
