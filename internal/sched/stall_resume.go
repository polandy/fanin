package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// StallResumeDetail leads the detail of a task fanind queued again by itself after its run stalled without a status
// (SCENARIOS AW-60).
const StallResumeDetail = "auto-resumed after a stall: "

// StallLeftLog is the log line of a stall that fanind leaves to the owner; its why attr names the reason.
const StallLeftLog = "sched: stall left to the owner"

var (
	// ErrNoTreeHeads is a BranchWork that cannot read a worktree's branch, so the worktree counts as not intact.
	ErrNoTreeHeads = errors.New("sched: no worktree head reader configured")
	// ErrTreeMoved is a worktree whose HEAD is not the run's branch.
	ErrTreeMoved = errors.New("sched: worktree is not on the run's branch")
)

// TreeHeads reads the branch a worktree has checked out; an optional part of a BranchWork.
type TreeHeads interface {
	Head(ctx context.Context, tree string) (string, error)
}

// stallTree is what a stall auto-resume reads of a run's worktree before the loop decides: the path and branch.
type stallTree struct {
	path, branch string
	ok           bool
}

// stallTreeOf names the worktree of run for its intact check; ok is false for a run without one.
func (s *Scheduler) stallTreeOf(ctx context.Context, p config.Project, run model.Run) (stallTree, error) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return stallTree{}, fmt.Errorf("sched: read task %s for its worktree: %w", run.TaskID, err)
	}
	tree, ok, err := s.treeFor(ctx, p, task, run.Hint)
	if err != nil || !ok {
		return stallTree{}, err
	}
	return stallTree{path: tree.Path, branch: run.Branch, ok: true}, nil
}

// treeIntact checks off the loop that the worktree has the run's branch checked out; nil means intact.
func (s *Scheduler) treeIntact(ctx context.Context, t stallTree) error {
	heads, ok := s.d.Branches.(TreeHeads)
	switch {
	case !t.ok || t.branch == "":
		return fmt.Errorf("%w: the run has no worktree or branch", ErrTreeMoved)
	case !ok:
		return ErrNoTreeHeads
	}
	head, err := heads.Head(ctx, t.path)
	if err != nil {
		return fmt.Errorf("sched: read the branch of worktree %s: %w", t.path, err)
	}
	if head != t.branch {
		return fmt.Errorf("%w: %s has %q checked out, want %q", ErrTreeMoved, t.path, head, t.branch)
	}
	return nil
}

// stallResume queues the task of a run blocked only on a stall again, once, instead of asking the owner; blocked is
// the detail the owner would have seen. It reports whether it did (SCENARIOS AW-60).
func (s *Scheduler) stallResume(ctx context.Context, p config.Project, run model.Run, blocked string,
	treeErr error) (bool, error) {
	why, err := s.stallResumeRefusal(ctx, p, run, treeWhy(treeErr))
	if err != nil {
		return false, err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if why != "" {
		log.InfoContext(ctx, StallLeftLog, "why", why)
		return false, nil
	}
	detail := StallResumeDetail + strings.TrimPrefix(blocked, BlockedDetail)
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return false, err
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, run.TaskID, model.TaskQueued, detail); err != nil {
			return err
		}
		if err := endRun(ctx, tx, run.ID, detail); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoResumed, Project: p.Name,
			TaskID: run.TaskID, RunID: run.ID, Detail: detail,
			Attrs: model.Attrs{model.AttrKind: model.AutoResumeStall}}); err != nil {
			return err
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return false, fmt.Errorf("sched: queue %s again after its stall: %w", run.TaskID, err)
	}
	log.WarnContext(ctx, "sched: "+detail, "agent", run.Worker.Agent)
	return true, s.drop(ctx, p, run.TaskID, &run)
}

// treeWhy is the refusal of a worktree check that answered err; "" for an intact worktree.
func treeWhy(err error) string {
	if err == nil {
		return ""
	}
	return "worktree not intact: " + err.Error()
}

// stallResumeRefusal says why the stall of run goes to the owner, tree being the worktree's refusal; "" means
// fanind may resume it.
func (s *Scheduler) stallResumeRefusal(ctx context.Context, p config.Project, run model.Run,
	tree string) (string, error) {
	if run.Worker.Pane == "" {
		return "the run has no pane", nil
	}
	if tree != "" {
		return tree, nil
	}
	if until, active := s.quotaUntil(); active {
		return fmt.Sprintf("usage-limit backoff until %s", until.UTC().Format("15:04 MST")), nil
	}
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return "", fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	if slices.ContainsFunc(evs, isStallResume) {
		return "second stall: the task was resumed after a stall already", nil
	}
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return "", fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if slices.ContainsFunc(runs, func(r model.Run) bool { return r.State == model.RunRolledOver }) {
		return "stall after a handover", nil
	}
	if limit := p.Budgets.MaxRunsPerTask; len(runs) >= limit {
		return "run budget spent: " + runsUsed(len(runs), limit), nil
	}
	return "", nil
}

// isStallResume reports whether ev is an auto_resumed after a stall.
func isStallResume(ev model.Event) bool {
	return ev.Type == model.EventAutoResumed && ev.Attrs[model.AttrKind] == model.AutoResumeStall
}
