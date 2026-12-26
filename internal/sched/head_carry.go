package sched

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// StartHeadUnreadLog is logged when origin's head cannot be read at the start of a follow-up run (SCENARIOS GH-105).
const StartHeadUnreadLog = "sched: head at the run's start unread; a head seen now counts as its push"

// headStep runs fn, one step of task id's way from a head to its gate, in the background; the step ends once the loop
// took what fn posted, so a step that starts the next one leaves no gap. A newer head seen meanwhile is read again once
// the last step ended (SCENARIOS GH-104).
func (s *Scheduler) headStep(ctx context.Context, log *slog.Logger, p config.Project, id model.TaskID,
	fn func(context.Context)) {
	s.heads.steps[id]++
	s.goCounted(ctx, log, func(ctx context.Context) {
		defer s.post(ctx, func(ctx context.Context) {
			if s.heads.steps[id]--; s.heads.steps[id] > 0 {
				return
			}
			delete(s.heads.steps, id)
			if s.heads.newer[id] == "" {
				return
			}
			delete(s.heads.newer, id)
			if err := s.readTaskHead(ctx, p, id); err != nil {
				s.fail(ctx, err)
			}
		})
		fn(ctx)
	})
}

// outrun reports whether a head newer than sha came during the steps of task id's way to a gate on sha. That gate must
// not start, since a gating task takes a new head without a scope check; the turn ends and the newer head gets its own.
func (s *Scheduler) outrun(id model.TaskID, sha string) bool {
	newer := s.heads.newer[id]
	if newer == "" || sha == "" {
		return false
	}
	if newer == sha {
		delete(s.heads.newer, id)
		return false
	}
	delete(s.heads.moving, id)
	s.heads.owed[id] = true
	return true
}

// readTaskHead reads the PR head of task id when the task still follows one.
func (s *Scheduler) readTaskHead(ctx context.Context, p config.Project, id model.TaskID) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	if run, pr, ok := headTarget(task, runs, s.heads.owed[id]); ok {
		s.readHead(ctx, p, id, run, pr)
	}
	return nil
}

// headStepping reports whether a step of task id's way from a head to its gate is in flight.
func (s *Scheduler) headStepping(id model.TaskID) bool { return s.heads.steps[id] > 0 }

// headDriven reports whether something still drives running task id to a gate on sha: a step in flight, the worker sent
// back on that head, or an armed head retry of the same head's turn. A step in flight for another head keeps sha as the newer one.
func (s *Scheduler) headDriven(ctx context.Context, id model.TaskID, sha string) (bool, error) {
	if s.headStepping(id) {
		if delete(s.heads.newer, id); s.heads.moving[id] != sha {
			s.heads.newer[id] = sha
		}
		return true, nil
	}
	if s.heads.sentBack[id] == sha {
		return true, nil
	}
	if s.heads.moving[id] != sha {
		return false, nil
	}
	retries, err := s.kindTimers(ctx, id, []string{TimerHeadRetry})
	return len(retries) > 0, err
}

// sentBackOn ends the head turn of task id on sha: its worker was sent back to work on that head.
func (s *Scheduler) sentBackOn(id model.TaskID, sha string) {
	s.heads.endTurn(id)
	s.heads.sentBack[id] = sha
}

// endTurn forgets the head turn of task id.
func (h *headState) endTurn(id model.TaskID) {
	delete(h.moving, id)
	delete(h.owed, id)
	delete(h.sentBack, id)
}

// rearmWorking arms the stall and timeout timers a working run lost while its task waited on a question.
func (s *Scheduler) rearmWorking(ctx context.Context, p config.Project, task model.Task, run model.Run) error {
	timers, err := s.taskTimers(ctx, task.ID)
	if err != nil {
		return err
	}
	missing := missingRunTimers(task, run, timers)
	if len(missing) == 0 {
		return nil
	}
	now := s.d.Clock.Now()
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return armTimers(ctx, tx, p, task.ID, now, missing...)
	})
}

// readStartHead is the head origin has for the branch of a follow-up run before its worker starts, "" for a first run
// or an unread head. It runs off the loop.
func (s *Scheduler) readStartHead(ctx context.Context, p config.Project, run model.Run, spec runtime.RunSpec) string {
	if run.Number <= 1 || spec.Branch == "" || s.d.Branches == nil {
		return ""
	}
	head, err := s.d.Branches.RemoteHead(ctx, spec.Worktree, spec.Branch)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, StartHeadUnreadLog, "branch", spec.Branch, "err", err)
		return ""
	}
	return head
}

// startAttrs is the attrs of the run_state event that starts run: the head its branch had, when read.
func (s *Scheduler) startAttrs(id model.RunID) model.Attrs {
	head := s.heads.begun[id]
	delete(s.heads.begun, id)
	if head == "" {
		return nil
	}
	return model.Attrs{model.AttrHead: head}
}

// carriedHead reports whether working run did not push sha: its branch had it when the run started, or fanind's own
// base merge made it on the way to the gate (SCENARIOS GH-105).
func (s *Scheduler) carriedHead(ctx context.Context, run model.Run, sha string) (bool, error) {
	if !atWork(run) {
		return false, nil
	}
	if s.heads.moving[run.TaskID] == sha || slices.Contains(s.made[run.TaskID], sha) {
		return true, nil
	}
	evs, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventRunState)
	if err != nil {
		return false, fmt.Errorf("sched: read the start head of run %s: %w", run.ID, err)
	}
	for _, ev := range evs {
		if ev.RunID == run.ID && ev.Attrs[model.AttrHead] == sha {
			return true, nil
		}
	}
	return false, nil
}

// retryCarried reads the PR head of task again when its newest run is at work on a head turn that is still open; the
// outage of that turn keeps counting (SCENARIOS GH-104, PH-15).
func (s *Scheduler) retryCarried(ctx context.Context, p config.Project, task model.Task, runs []model.Run) bool {
	run, pr, ok := headTarget(task, runs, false)
	if !ok || !atWork(run) || s.heads.moving[task.ID] == "" {
		return false
	}
	s.readHead(ctx, p, task.ID, run, pr)
	return true
}

// atWork reports whether run is working or stalled.
func atWork(run model.Run) bool {
	return run.State == model.RunWorking || run.State == model.RunStalled
}

// tellCarried tells run once that its PR is gated on sha, which an earlier run pushed.
func (s *Scheduler) tellCarried(ctx context.Context, p config.Project, run model.Run, pr int, sha string) error {
	evs, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventWorkerNudged)
	if err != nil {
		return fmt.Errorf("sched: read the nudges of %s: %w", run.TaskID, err)
	}
	for _, ev := range evs {
		if ev.RunID == run.ID && ev.Detail == string(prompt.NudgeHeadMoved) {
			return nil
		}
	}
	return s.nudgeWith(ctx, p, run, prompt.NudgeHeadMoved, prompt.Vars{Hint: headAt(pr, sha)}, nil, nil)
}

// headTurnOpen reports whether a head move, not a report, brought run on its way to the gate and that gate has not
// started yet.
func (s *Scheduler) headTurnOpen(run model.Run) bool {
	return s.heads.moving[run.TaskID] != "" || run.State == model.RunReported && run.Result == nil
}

// headLeftRed gates the PR of a head move with fanin/scope red once the owner left its scope as is; it reports
// whether q was that question (SCENARIOS GH-104).
func (s *Scheduler) headLeftRed(ctx context.Context, p config.Project, task model.Task, run model.Run) (bool, error) {
	if run.Result != nil && s.heads.moving[run.TaskID] == "" || run.State.Terminal() {
		return false, nil
	}
	q, ok, err := s.pendingScopeAnswer(ctx, run)
	if err != nil || !ok || q.Answer == model.ScopeWiden || !strings.Contains(q.Question, scopeRaisedMarker) {
		return false, err
	}
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s: %w", task.ID, err)
	}
	last, pr, ok := gatedPR(task, runs)
	if !ok || last.ID != run.ID {
		return false, nil
	}
	if q.Answer == model.ScopeHinted {
		return true, s.repostScope(ctx, p, task.ID)
	}
	return true, s.gateScopeRed(ctx, p, run, pr, q.Head)
}

// toReported moves run to reported with detail in tx, a stalled one by way of working.
func toReported(ctx context.Context, tx *store.Tx, run model.Run, detail string) error {
	if run.State == model.RunStalled {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, detail); err != nil {
			return err
		}
	}
	return tx.SetRunState(ctx, run.ID, model.RunReported, detail)
}

// toSucceeded ends the merged run id in tx; one still at work on a head it did not push is reported first (GH-105).
func toSucceeded(ctx context.Context, tx *store.Tx, id model.RunID, detail string) error {
	run, err := tx.Run(ctx, id)
	if err != nil {
		return err
	}
	if atWork(run) {
		if err := toReported(ctx, tx, run, HeadDetail); err != nil {
			return err
		}
	}
	return tx.SetRunState(ctx, id, model.RunSucceeded, detail)
}
