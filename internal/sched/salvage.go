package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	// WipBranchPrefix leads the branch a cancelled task's unpushed work is pushed to; the task ID follows (SP-36).
	WipBranchPrefix = "wip/"
	// salvageMessage is the commit message of the uncommitted work of a cancelled run.
	salvageMessage = "chore(wip): save the work of cancelled run %d"
	// SalvagedLog is logged once a cancelled run's work is on origin.
	SalvagedLog = "sched: cancelled run's work pushed"
	// SalvageFailedLog is logged when a cancelled run's work could not be pushed; its worktree stays.
	SalvageFailedLog = "sched: cannot push the cancelled run's work; its worktree stays"
)

// salvageCancelled stops the live worker of cancelled task id and pushes the work its kept worktree holds to
// wip/<id>, or to the branch its replacement continues when that is the run's branch; a queued replacement without
// a branch or a run then continues the pushed branch. The replacement is not dispatched until the push answered
// (SCENARIOS SP-36).
func (s *Scheduler) salvageCancelled(ctx context.Context, p config.Project, id model.TaskID) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read cancelled task %s: %w", id, err)
	}
	repl := task.SupersededBy
	delete(s.salvaging, repl)
	sv, ok := s.d.Branches.(Salvager)
	if task.Shape != model.ShapePR || !ok {
		return nil
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil || len(runs) == 0 {
		if err != nil {
			err = fmt.Errorf("sched: read the runs of cancelled task %s: %w", id, err)
		}
		return err
	}
	last := runs[len(runs)-1]
	tree, kept, err := s.keptTree(ctx, p, task, last)
	if err != nil || !kept {
		return err
	}
	target := WipBranchPrefix + string(id)
	if repl != "" {
		r, err := s.d.Store.Task(ctx, repl)
		if err != nil {
			return fmt.Errorf("sched: read replacement %s of %s: %w", repl, id, err)
		}
		if r.Branch != "" && r.Branch == tree.Branch {
			target = r.Branch
		}
		s.salvaging[repl] = true
	}
	live, err := s.unclosedRuns()
	if err != nil {
		return err
	}
	stop := live[last.ID] && last.Worker.Pane != "" && !s.closing[last.ID]
	if stop {
		s.unwatch(last.ID)
		s.closing[last.ID] = true
	}
	s.salvaging[id] = true
	log := s.logFor(p.Name, id, last.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		var stopErr error
		if stop {
			stopErr = s.d.Runtime.Stop(ctx, handle(p.Name, last))
		}
		pushed, err := sv.Salvage(ctx, p, tree.Path, target, fmt.Sprintf(salvageMessage, last.Number))
		s.post(ctx, func(ctx context.Context) {
			delete(s.salvaging, id)
			delete(s.salvaging, repl)
			if stop {
				delete(s.closing, last.ID)
				if err := s.markClosed(ctx, last, stopErr); err != nil {
					log.WarnContext(ctx, paneCloseByHand, "agent", last.Worker.Agent, "err", err)
				}
			}
			if err != nil {
				log.ErrorContext(ctx, SalvageFailedLog, "worktree", tree.Path, "branch", target, "err", err)
				return
			}
			if !pushed {
				return
			}
			log.InfoContext(ctx, SalvagedLog, "worktree", tree.Path, "branch", target, "replacement", repl)
			if err := s.continueSalvaged(ctx, repl, target); err != nil {
				s.fail(ctx, err)
			}
		})
	})
	return nil
}

// keptTree is the worktree of task's run last while its resource is still open.
func (s *Scheduler) keptTree(ctx context.Context, p config.Project, task model.Task, last model.Run) (
	treeRef, bool, error) {
	open, err := s.d.Store.OpenResources(ctx, p.Name)
	if err != nil {
		return treeRef{}, false, fmt.Errorf("sched: read the open worktrees of %s: %w", p.Name, err)
	}
	for _, r := range open {
		if r.Kind == model.ResourceWorktree && r.TaskID == task.ID {
			tree, ok, err := s.treeFor(ctx, p, task, last.Hint)
			return treeRef{Path: r.Locator, Branch: tree.Branch}, ok, err
		}
	}
	return treeRef{}, false, nil
}

// treeRef is a worktree path and the branch checked out there.
type treeRef struct{ Path, Branch string }

// continueSalvaged lets replacement repl continue branch when it is queued with no branch and no run yet.
func (s *Scheduler) continueSalvaged(ctx context.Context, repl model.TaskID, branch string) error {
	if repl == "" {
		return nil
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		r, err := tx.Task(ctx, repl)
		if err != nil || r.State != model.TaskQueued || r.Branch != "" {
			return err
		}
		if _, err := tx.LatestRun(ctx, repl); !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return tx.SetTaskBranch(ctx, repl, branch)
	})
	if err != nil {
		return fmt.Errorf("sched: let replacement %s continue %s: %w", repl, branch, err)
	}
	return nil
}

// holdingStates are the states of a task whose worker works or may work again in its worktree (SP-37).
var holdingStates = []model.TaskState{model.TaskRunning, model.TaskNeedsOwner, model.TaskPaused}

// cancelUnread reports whether a task t replaces was cancelled by an event the loop has not applied yet (SP-36).
func (s *Scheduler) cancelUnread(ctx context.Context, p config.Project, id model.TaskID) (bool, error) {
	for from := s.cursors[p.Name]; ; {
		evs, err := s.d.Store.EventsAfter(ctx, from, EventBatch)
		if err != nil {
			return false, fmt.Errorf("sched: read the events after %d: %w", from, err)
		}
		for _, ev := range evs {
			from = ev.Seq
			if ev.Project != p.Name || ev.Type != model.EventTaskCancelled {
				continue
			}
			old, err := s.d.Store.Task(ctx, ev.TaskID)
			if err != nil {
				return false, fmt.Errorf("sched: read cancelled task %s: %w", ev.TaskID, err)
			}
			if old.SupersededBy == id {
				return true, nil
			}
		}
		if len(evs) < EventBatch {
			return false, nil
		}
	}
}

// branchWait reports whether task t may not start yet: the work of the task it replaces is being pushed, or another
// task of p that is running, needs the owner or is paused holds the branch t continues (SCENARIOS SP-36, SP-37).
func (s *Scheduler) branchWait(ctx context.Context, p config.Project, t model.Task) (bool, error) {
	if s.salvaging[t.ID] {
		return true, nil
	}
	if t.Branch == "" {
		return s.cancelUnread(ctx, p, t.ID)
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return false, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	for _, o := range tasks {
		if o.ID == t.ID || !slices.Contains(holdingStates, o.State) {
			continue
		}
		if o.Branch == t.Branch {
			return true, nil
		}
		runs, err := s.d.Store.Runs(ctx, o.ID)
		if err != nil {
			return false, fmt.Errorf("sched: read the runs of %s: %w", o.ID, err)
		}
		for _, r := range runs {
			if tree, ok := treeOf(p, o, r.Hint); r.Branch == t.Branch || ok && tree.Branch == t.Branch {
				return true, nil
			}
		}
	}
	// Read last: a cancel committed after the tasks were read is still unread here.
	return s.cancelUnread(ctx, p, t.ID)
}
