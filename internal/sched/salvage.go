package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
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

// The details of a salvage_ended event (SCENARIOS SP-42).
const (
	// SalvagePushedDetail is followed by the branch the work was pushed to.
	SalvagePushedDetail = "work pushed to "
	// SalvageNothingDetail is the detail of a worktree without work past the base.
	SalvageNothingDetail = "no work to push"
	// SalvageFailedDetail is followed by the cause; the worktree stays.
	SalvageFailedDetail = "work not pushed: "
)

// salvageJob is the salvage a cancelled task still owes: its last run, that run's worktree and the seq of its cancel.
type salvageJob struct {
	last      model.Run
	tree      treeRef
	cancelSeq int64
}

// salvageCancelled starts the salvage of cancelled task id unless one runs, ended, or has nothing to save
// (SCENARIOS SP-36).
func (s *Scheduler) salvageCancelled(ctx context.Context, p config.Project, id model.TaskID) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read cancelled task %s: %w", id, err)
	}
	delete(s.salvaging, task.SupersededBy)
	if s.salvaging[id] {
		return nil
	}
	job, owed, err := s.salvageOwed(ctx, p, task)
	if err != nil || !owed {
		return err
	}
	return s.startSalvage(ctx, p, task, job)
}

// salvageOwed reads from the store whether the work of task still has to be saved: it is canceled, its run's worktree
// is open and never tried by the reaper, and no salvage ended since the cancel (SCENARIOS SP-42).
func (s *Scheduler) salvageOwed(ctx context.Context, p config.Project, task model.Task) (salvageJob, bool, error) {
	if _, ok := s.d.Branches.(Salvager); !ok || task.Shape != model.ShapePR || task.State != model.TaskCanceled {
		return salvageJob{}, false, nil
	}
	cancelled, err := s.lastSeq(ctx, task.ID, model.EventTaskCancelled)
	if err != nil || cancelled == 0 {
		return salvageJob{}, false, err
	}
	ended, err := s.lastSeq(ctx, task.ID, model.EventSalvageEnded)
	if err != nil || ended > cancelled {
		return salvageJob{}, false, err
	}
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil {
		return salvageJob{}, false, fmt.Errorf("sched: read the runs of cancelled task %s: %w", task.ID, err)
	}
	if len(runs) == 0 {
		return salvageJob{}, false, nil
	}
	last := runs[len(runs)-1]
	tree, kept, err := s.keptTree(ctx, p, task, last)
	return salvageJob{last: last, tree: tree, cancelSeq: cancelled}, kept, err
}

// lastSeq is the seq of the newest event of typ of task id, 0 when it has none.
func (s *Scheduler) lastSeq(ctx context.Context, id model.TaskID, typ model.EventType) (int64, error) {
	ev, err := s.d.Store.LastTaskEvent(ctx, id, typ)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("sched: read the last %s of %s: %w", typ, id, err)
	}
	return ev.Seq, nil
}

// salvageTarget is the task at the end of task's superseded_by chain, empty without one, and the branch the work on
// branch goes to: that task's when it continues branch, else wip/<task>.
func salvageTarget(task model.Task, branch string, read func(model.TaskID) (model.Task, error)) (model.TaskID, string,
	error) {
	target := WipBranchPrefix + string(task.ID)
	end, err := model.ResolveAfter(task.ID, read)
	if err != nil {
		return "", "", fmt.Errorf("sched: read the replacement of %s: %w", task.ID, err)
	}
	if end.ID == task.ID {
		return "", target, nil
	}
	if end.Branch != "" && end.Branch == branch {
		target = end.Branch
	}
	return end.ID, target, nil
}

// startSalvage stops the live worker of job's run and pushes the work its worktree holds, off the loop. Its end is
// recorded once; one that cannot be recorded leaves the salvage owed, so the next reconciliation pass runs it again.
func (s *Scheduler) startSalvage(ctx context.Context, p config.Project, task model.Task, job salvageJob) error {
	last, id := job.last, task.ID
	_, target, err := salvageTarget(task, job.tree.Branch, func(id model.TaskID) (model.Task, error) {
		return s.d.Store.TaskRef(ctx, id)
	})
	if err != nil {
		return err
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
		pushed := false
		err := safego.Call(ctx, func(ctx context.Context) (err error) {
			pushed, err = s.d.Branches.(Salvager).Salvage(ctx, p, job.tree.Path, target,
				fmt.Sprintf(salvageMessage, last.Number))
			return err
		})
		s.post(ctx, func(ctx context.Context) {
			delete(s.salvaging, id)
			if stop {
				delete(s.closing, last.ID)
				if err := s.markClosed(ctx, last, stopErr); err != nil {
					log.WarnContext(ctx, paneCloseByHand, "agent", last.Worker.Agent, "err", err)
				}
			}
			s.salvageAnswered(ctx, p, id, job, target, pushed, err)
		})
	})
	return nil
}

// salvageAnswered records the end of the salvage of task id once the push of job to target answered with pushed and
// err, or pushes again when its replacement needs another branch.
func (s *Scheduler) salvageAnswered(ctx context.Context, p config.Project, id model.TaskID, job salvageJob, target string,
	pushed bool, err error) {
	log := s.logFor(p.Name, id, job.last.ID).With("worktree", job.tree.Path, "branch", target)
	if err != nil {
		log.ErrorContext(ctx, SalvageFailedLog, "err", err)
	}
	repl, moved, endErr := s.endSalvage(ctx, p, id, job.tree.Branch, target, pushed, err)
	switch {
	case endErr != nil:
		s.fail(ctx, endErr)
	case moved:
		if err := s.salvageCancelled(ctx, p, id); err != nil {
			s.fail(ctx, err)
		}
	case err == nil && pushed:
		log.InfoContext(ctx, SalvagedLog, "replacement", repl)
	}
}

// endSalvage records the end of the salvage of task id to target and lets its replacement continue a pushed target, in
// one transaction. Moved means a replacement named meanwhile needs the work on another branch: nothing is recorded.
func (s *Scheduler) endSalvage(ctx context.Context, p config.Project, id model.TaskID, branch, target string,
	pushed bool, cause error) (repl model.TaskID, moved bool, err error) {
	detail := SalvageNothingDetail
	switch {
	case cause != nil:
		detail = SalvageFailedDetail + cause.Error()
	case pushed:
		detail = SalvagePushedDetail + target
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		var now string
		repl, now, err = salvageTarget(task, branch, func(id model.TaskID) (model.Task, error) { return tx.TaskRef(ctx, id) })
		if moved = now != target; err != nil || moved {
			return err
		}
		if pushed && cause == nil && repl != "" {
			if err := continueSalvaged(ctx, tx, repl, target); err != nil {
				return err
			}
		}
		return appendSalvageEnd(ctx, tx, p.Name, id, detail)
	})
	if err != nil {
		return "", false, fmt.Errorf("sched: record the end of the salvage of %s: %w", id, err)
	}
	return repl, moved, nil
}

// appendSalvageEnd ends the wait for the salvage of task id with detail.
func appendSalvageEnd(ctx context.Context, tx *store.Tx, project string, id model.TaskID, detail string) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventSalvageEnded, Project: project, TaskID: id, Detail: detail})
	return err
}

// quarantinedSalvage reads what the quarantine of ev has to end: a salvage ev's task still owes and no job runs, when ev
// is its cancel. The returned func records that end, or fails with the read error (SCENARIOS SP-42).
func (s *Scheduler) quarantinedSalvage(ctx context.Context, ev model.Event, cause error) func(context.Context, *store.Tx) error {
	owed, err := s.quarantineOwes(ctx, ev)
	return func(ctx context.Context, tx *store.Tx) error {
		if err != nil || !owed {
			return err
		}
		return appendSalvageEnd(ctx, tx, ev.Project, ev.TaskID, SalvageFailedDetail+cause.Error())
	}
}

// quarantineOwes reports whether ev is the cancel of a task whose salvage is owed and not running.
func (s *Scheduler) quarantineOwes(ctx context.Context, ev model.Event) (bool, error) {
	p, ok := s.project(ev.Project)
	if !ok || ev.Type != model.EventTaskCancelled {
		return false, nil
	}
	task, err := s.d.Store.Task(ctx, ev.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: read cancelled task %s: %w", ev.TaskID, err)
	}
	delete(s.salvaging, task.SupersededBy)
	if s.salvaging[task.ID] {
		return false, nil
	}
	_, owed, err := s.salvageOwed(ctx, p, task)
	return owed, err
}

// resumeSalvages starts the salvages the store still owes that no job of this process runs, as after a restart. One
// that cannot start holds its project for a retry and ends as failed after EventAttempts (SCENARIOS SP-42).
func (s *Scheduler) resumeSalvages(ctx context.Context) error {
	for _, p := range s.projects {
		if s.errHeld(p.Name) {
			continue
		}
		open, err := s.d.Store.OpenResources(ctx, p.Name)
		if err != nil {
			return fmt.Errorf("sched: read the open worktrees of %s: %w", p.Name, err)
		}
		for _, r := range open {
			if r.Kind != model.ResourceWorktree || s.salvaging[r.TaskID] {
				continue
			}
			if err := s.resumeSalvage(ctx, p, r.TaskID); err != nil {
				if err = s.salvageRefused(ctx, p, r.TaskID, err); err != nil {
					return err
				}
				continue
			}
			delete(s.salvageTries, r.TaskID)
		}
	}
	return nil
}

// resumeSalvage starts the salvage task id still owes; a cancel the loop has not read yet is left to its event.
func (s *Scheduler) resumeSalvage(ctx context.Context, p config.Project, id model.TaskID) error {
	task, err := s.d.Store.Task(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sched: read cancelled task %s: %w", id, err)
	}
	job, owed, err := s.salvageOwed(ctx, p, task)
	if err != nil || !owed || job.cancelSeq > s.cursors[p.Name] {
		return err
	}
	return s.startSalvage(ctx, p, task, job)
}

// salvageRefused counts a resumed salvage of task id that could not start and holds its project for the retry; the
// EventAttempts-th ends the salvage as failed.
func (s *Scheduler) salvageRefused(ctx context.Context, p config.Project, id model.TaskID, cause error) error {
	log := s.logFor(p.Name, id, "")
	s.salvageTries[id]++
	if s.salvageTries[id] < EventAttempts {
		s.holdProject(ctx, p.Name, log, cause)
		return nil
	}
	log.ErrorContext(ctx, SalvageFailedLog, "err", cause)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return appendSalvageEnd(ctx, tx, p.Name, id, SalvageFailedDetail+cause.Error())
	})
	if err != nil {
		return fmt.Errorf("sched: record the end of the salvage of %s: %w", id, err)
	}
	delete(s.salvageTries, id)
	return nil
}

// keptTree is the worktree of task's run last while its resource is still open. The reaper leaves a worktree alone
// while a salvage is owed, so one it already failed on is past its salvage.
func (s *Scheduler) keptTree(ctx context.Context, p config.Project, task model.Task, last model.Run) (
	treeRef, bool, error) {
	open, err := s.d.Store.OpenResources(ctx, p.Name)
	if err != nil {
		return treeRef{}, false, fmt.Errorf("sched: read the open worktrees of %s: %w", p.Name, err)
	}
	for _, r := range open {
		if r.Kind == model.ResourceWorktree && r.TaskID == task.ID && r.LastError == "" {
			tree, ok, err := s.treeFor(ctx, p, task, last.Hint)
			return treeRef{Path: r.Locator, Branch: tree.Branch}, ok, err
		}
	}
	return treeRef{}, false, nil
}

// treeRef is a worktree path and the branch checked out there.
type treeRef struct{ Path, Branch string }

// continueSalvaged lets replacement repl continue branch when it is queued with no branch and no run yet.
func continueSalvaged(ctx context.Context, tx *store.Tx, repl model.TaskID, branch string) error {
	r, err := tx.TaskRef(ctx, repl)
	if err != nil || r.State != model.TaskQueued || r.Branch != "" {
		return err
	}
	if _, err := tx.LatestRun(ctx, repl); !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return tx.SetTaskBranch(ctx, repl, branch)
}

// holdingStates are the states of a task whose worker works or may work again in its worktree (SP-37).
var holdingStates = []model.TaskState{model.TaskRunning, model.TaskNeedsOwner, model.TaskPaused}

// salvageWait reports whether the work of a cancelled task that task id replaces is not saved yet.
func (s *Scheduler) salvageWait(ctx context.Context, p config.Project, id model.TaskID) (bool, error) {
	olds, err := s.d.Store.CanceledFor(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read the tasks %s replaces: %w", id, err)
	}
	for _, old := range olds {
		if held, err := s.salvageHeld(ctx, p, old); err != nil || held {
			return held, err
		}
	}
	return false, nil
}

// branchWait reports whether task t may not start yet: the work of a task it replaces is not saved yet, or another
// task of p that is running, needs the owner or is paused holds the branch t continues (SCENARIOS SP-36, SP-37).
func (s *Scheduler) branchWait(ctx context.Context, p config.Project, t model.Task) (bool, error) {
	if t.Branch == "" {
		return s.salvageWait(ctx, p, t.ID)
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
	// Read last: a cancel committed after the tasks were read owes its salvage here.
	return s.salvageWait(ctx, p, t.ID)
}
