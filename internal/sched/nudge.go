package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/screen"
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
	BlockedDetail     = "blocked "
	PausedDetail      = "paused "
	NudgeFailedDetail = "nudge to "
	StalledDetail     = "stalled: "
	// MessageNotSubmitted names the cause of a message fanind typed into a pane that stayed unsent.
	MessageNotSubmitted = "message not submitted"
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
		if run, moved, err = markStalled(ctx, tx, id, detail, why); err != nil || tail == "" {
			return err
		}
		return tx.SetRunTail(ctx, id, tail)
	})
	if err != nil {
		return fmt.Errorf("sched: mark run %s stalled: %w", id, err)
	}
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
	if run.Budget.Stalls <= StallNudges {
		return s.nudge(ctx, p, run, prompt.NudgeStall, nil)
	}
	reason := fmt.Sprintf("no progress for %s after the stall nudge; tail: %s", p.StallAfter.Std(),
		s.lastWords(run))
	if why == model.StallUnsentInput {
		reason = fmt.Sprintf("%s: fanin's text stayed in the input box after the Enter retries; tail: %s",
			MessageNotSubmitted, s.lastWords(run))
	}
	return s.handOver(ctx, p, run, reason, model.RolloverStall, model.TaskNeedsOwner)
}

// silentStop climbs the ladder of a worker that stopped without a result: a live footer is awaited again, then
// NUDGE_CONTINUE, then NUDGE_SECURE while commits may be unpushed, then the task waits for the owner (AW-11).
func (s *Scheduler) silentStop(ctx context.Context, p config.Project, w *watch, ev runtime.RunEvent) error {
	log := s.logFor(p.Name, w.run.TaskID, w.run.ID)
	if ev.Tail != "" {
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunTail(ctx, w.run.ID, ev.Tail)
		})
		if err != nil {
			return fmt.Errorf("sched: store the tail of run %s: %w", w.run.ID, err)
		}
	}
	run, ok, err := s.liveRun(ctx, w.run.TaskID, w.run.ID)
	if err != nil || !ok || run.State == model.RunReported {
		return err
	}
	log.InfoContext(ctx, "sched: worker stopped without a result", "agent", run.Worker.Agent,
		"last_words", ev.LastWords)
	b := run.Budget
	switch {
	case ev.BGFooter && b.FooterWaits < MaxFooterWaits:
		return s.awaitFooter(ctx, p, run)
	case b.ContinueNudges < ContinueNudges:
		return s.nudge(ctx, p, run, prompt.NudgeContinue, func(b *model.Budget) { b.ContinueNudges++ })
	}
	h := handle(p.Name, run)
	s.goCounted(ctx, log, func(ctx context.Context) {
		commits, err := []string(nil), ErrNoScan
		if s.d.Unpushed != nil {
			commits, err = s.d.Unpushed.Unpushed(ctx, p, run.Branch)
		}
		s.post(ctx, func(ctx context.Context) {
			if err := s.afterScan(ctx, p, h, ev, commits, err); err != nil {
				s.fail(ctx, err)
			}
		})
	})
	return nil
}

// afterScan sends NUDGE_SECURE once while commits are unpushed or cannot be listed, else asks the owner with the
// unpushed commits and the tail (AW-11, AW-12).
func (s *Scheduler) afterScan(ctx context.Context, p config.Project, h runtime.RunHandle, ev runtime.RunEvent,
	commits []string, scanErr error) error {
	w := s.watched[h.RunID]
	if w == nil || w.last.Type != runtime.RunEventIdle {
		return nil
	}
	run, ok, err := s.liveRun(ctx, h.TaskID, h.RunID)
	if err != nil || !ok || run.State == model.RunReported {
		return err
	}
	unpushed := strings.Join(commits, ", ")
	switch {
	case scanErr != nil:
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: unpushed commits unknown", "err", scanErr)
		unpushed = unpushedUnknown
	case len(commits) == 0:
		unpushed = unpushedNone
	}
	if run.Budget.SecureNudges < SecureNudges && unpushed != unpushedNone {
		name, err := s.secureNudge(ctx, p, run)
		if err != nil {
			return err
		}
		return s.nudge(ctx, p, run, name, func(b *model.Budget) { b.SecureNudges++ })
	}
	cause, keep := NoStatus, unpushed != unpushedNone
	if screen.UnsentInput(ev.Tail) {
		cause, keep = MessageNotSubmitted, true
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s for its stuck question: %w", run.TaskID, err)
	}
	var attrs model.Attrs
	if keep || task.PR != 0 {
		attrs = model.Attrs{model.AttrResume: model.AttrTrue}
	}
	detail := fmt.Sprintf("%s%s: %s; unpushed: %s; tail: %s", BlockedDetail, run.Worker.Agent, cause, unpushed,
		model.CapField(ev.LastWords))
	_, err = s.toOwnerWith(ctx, p, run, model.TaskNeedsOwner, attrs, fixedDetail(detail))
	return err
}

// logReader reads a log tail for a nudge off the loop's goroutine; "" leaves the log out.
type logReader func(ctx context.Context) string

// nudge counts the nudge with count, records worker_nudged and sends the text in the background; a nudge that
// cannot be delivered fails the run at once (AW-13).
func (s *Scheduler) nudge(ctx context.Context, p config.Project, run model.Run, name prompt.Name,
	count func(*model.Budget)) error {
	return s.nudgeWith(ctx, p, run, name, prompt.Vars{}, nil, count)
}

// nudgeWith is nudge with hint filled into the template.
func (s *Scheduler) nudgeWith(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
	failLog logReader, count func(*model.Budget)) error {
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
			if err := tx.SetRunCounts(ctx, run.ID, cur.Budget); err != nil {
				return err
			}
		}
		phase, label := nudgePhase(name, before, cur.Budget.FixRounds)
		if err := tx.BeginPhase(ctx, run.ID, phase, label); err != nil {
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
			if tail := failLog(ctx); tail != "" {
				v.Log = tail
				if withLog, rerr := prompt.Render(name, v); rerr == nil {
					text = withLog
				}
			}
		}
		err := promptSubmitted(ctx, s.d.Runtime, log, h, text)
		s.post(ctx, func(ctx context.Context) {
			if err != nil && ctx.Err() == nil {
				s.nudgeFailed(ctx, p, run, err)
			}
		})
	})
	return nil
}

// nudgePhase names the token phase a nudge opens: a fix round when it counted one, else the nudge itself.
func nudgePhase(name prompt.Name, roundsBefore, roundsAfter int) (model.Phase, string) {
	if roundsAfter > roundsBefore {
		return model.PhaseFix, fmt.Sprintf("fix-%d", roundsAfter)
	}
	return model.PhaseNudge, string(name)
}

// nudgeFailed ends the run and its task failed, or queues the task again when the worker's terminal is gone (HC-11): nothing is awaited after a lost nudge (AW-13).
func (s *Scheduler) nudgeFailed(ctx context.Context, p config.Project, run model.Run, cause error) {
	detail := fmt.Sprintf("%s%s failed: %v", NudgeFailedDetail, run.Worker.Agent, cause)
	gone := errors.Is(cause, runtime.ErrTerminalGone)
	s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: nudge failed", "agent", run.Worker.Agent,
		"err", cause)
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err == nil {
		err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			cur, err := tx.Run(ctx, run.ID)
			if err != nil {
				return err
			}
			if cur.State.CanTransition(model.RunFailed) == nil {
				if err := tx.SetRunState(ctx, run.ID, model.RunFailed, detail); err != nil {
					return err
				}
			}
			task, err := tx.Task(ctx, run.TaskID)
			if err != nil {
				return err
			}
			if gone && task.State.CanTransition(model.TaskQueued) == nil {
				// The worker is gone, not the task: a new run continues it (HC-11).
				if err := tx.SetTaskState(ctx, run.TaskID, model.TaskQueued, detail); err != nil {
					return err
				}
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: p.Name,
					TaskID: run.TaskID, RunID: run.ID, Detail: detail}); err != nil {
					return err
				}
			} else if task.State.CanTransition(model.TaskFailed) == nil {
				if err := tx.SetTaskState(ctx, run.TaskID, model.TaskFailed, detail); err != nil {
					return err
				}
			}
			return disarm(ctx, tx, timers)
		})
	}
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: record the failed nudge of %s: %w", run.ID, err))
		return
	}
	s.unwatch(run.ID)
}

// toOwner moves the run's task to state with detail and disarms its timers; a pause also ends the run canceled and
// closes its pane, so the slot is free (AW-16), else the worker's pane stays open. A move to needs_owner asks the
// owner's stuck question in the same transaction (OA-16).
func (s *Scheduler) toOwner(ctx context.Context, p config.Project, run model.Run, state model.TaskState,
	detail string) error {
	_, err := s.toOwnerWith(ctx, p, run, state, nil, fixedDetail(detail))
	return err
}

// toOwnerWith is toOwner whose detail build writes first in the move's transaction; it returns that detail.
func (s *Scheduler) toOwnerWith(ctx context.Context, p config.Project, run model.Run, state model.TaskState,
	attrs model.Attrs, build detailTx) (string, error) {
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
		if state == model.TaskPaused {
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
	if state == model.TaskPaused && run.Worker.Pane != "" {
		s.closePane(ctx, p, run)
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
func (s *Scheduler) lastWords(run model.Run) string {
	if w := s.watched[run.ID]; w != nil && w.last.LastWords != "" {
		return model.CapField(w.last.LastWords)
	}
	return model.CapField(lastLines(run.Tail, 1))
}

// lastLines is the last n non-empty lines of text.
func lastLines(text string, n int) string {
	var out []string
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			out = append([]string{lines[i]}, out...)
		}
	}
	return strings.Join(out, "\n")
}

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
