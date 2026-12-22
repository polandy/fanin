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

const (
	// StackOrphanDetail leads the question of a stacked task whose predecessor ended without a merge (SCENARIOS CH-87).
	StackOrphanDetail = "stacked task lost its predecessor: "
	// StackReplayDetail leads the question of a stacked branch that could not be brought onto the base.
	StackReplayDetail = "replay of the stacked branch failed: "
	// StackRecheck is how often a stacked worktree is read again for a merge of the predecessor's head.
	StackRecheck = 5 * time.Minute
	// StackReplayTries is how many replays may fail or meet uncommitted work before the owner is asked.
	StackReplayTries = 3
	// stackCompareFailed is logged when a move of the predecessor could not be compared; it then counts as shared.
	stackCompareFailed = "sched: cannot compare the predecessor's move with the stacked task's files, counting it as shared"
)

// stackPass is the loop's view of the stacked tasks: busy marks background work in flight, checked the last read of a
// worktree that is behind, tries the failed replays and retryAt when the next one may run.
type stackPass struct {
	busy    map[model.TaskID]bool
	checked map[model.TaskID]time.Time
	tries   map[model.TaskID]int
	retryAt map[model.TaskID]time.Time
}

func newStackPass() stackPass {
	return stackPass{busy: map[model.TaskID]bool{}, checked: map[model.TaskID]time.Time{}, tries: map[model.TaskID]int{},
		retryAt: map[model.TaskID]time.Time{}}
}

// syncStacks moves every active stack relation on; it reads all its state from the store, so a restart goes on where
// it was (SCENARIOS CH-80 to CH-88).
func (s *Scheduler) syncStacks(ctx context.Context) error {
	if _, off := s.quotaUntil(); off || s.d.stackWork() == nil {
		return nil
	}
	for _, p := range s.projects {
		if s.errHeld(p.Name) {
			continue
		}
		active, err := s.d.Store.ActiveStacks(ctx, p.Name)
		if err != nil {
			return fmt.Errorf("sched: %w", err)
		}
		for _, st := range active {
			if s.stacks.busy[st.TaskID] {
				continue
			}
			if err := s.stackStep(ctx, p, st); err != nil {
				return fmt.Errorf("sched: sync the stacked task %s: %w", st.TaskID, err)
			}
		}
	}
	return nil
}

// stackStep takes the next step of st: end it with its predecessor, or keep it in sync while both are open.
func (s *Scheduler) stackStep(ctx context.Context, p config.Project, st model.RunStack) error {
	task, err := s.d.Store.Task(ctx, st.TaskID)
	if err != nil {
		return err
	}
	run, err := s.d.Store.Run(ctx, st.RunID)
	if err != nil {
		return err
	}
	st, on, err := s.stackOnNow(ctx, st)
	if err != nil {
		return err
	}
	working := task.State == model.TaskRunning && liveWorker(run)
	merged, err := s.stackMerged(ctx, on)
	switch {
	case err != nil:
		return err
	case merged && !working && (task.State == model.TaskQueued || task.State == model.TaskRunning && run.State == model.RunReported):
		return s.landStack(ctx, p, task, run, st)
	case merged:
		return nil
	}
	if gone, err := s.stackLost(ctx, on); err != nil || gone {
		if err != nil || task.State != model.TaskRunning || run.State == model.RunStarting {
			return err
		}
		return s.orphanStack(ctx, p, run, st, on)
	}
	if task.State != model.TaskRunning {
		return nil
	}
	switch run.State {
	case model.RunWorking, model.RunStalled:
		if st.Behind() && (st.Told != st.Head || s.recheckDue(st.TaskID)) {
			s.compareStack(ctx, p, task, run, st)
		}
	case model.RunReported:
		if st.Done != st.Head && (st.Done == "" || st.Told != st.Head) {
			return s.stackDone(ctx, p, task, run, st)
		}
	}
	return nil
}

// recheckDue reports whether the worktree of id, told of its predecessor's head, is read again for that head.
func (s *Scheduler) recheckDue(id model.TaskID) bool {
	return !s.d.Clock.Now().Before(s.stacks.checked[id].Add(StackRecheck))
}

// stackOnNow resolves st's predecessor through superseded_by and stores the newest head its gate has read.
func (s *Scheduler) stackOnNow(ctx context.Context, st model.RunStack) (model.RunStack, model.Task, error) {
	id, err := s.d.Store.ResolveAfter(ctx, st.On)
	if err != nil {
		return st, model.Task{}, err
	}
	on, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return st, model.Task{}, err
	}
	next := st
	if id != st.On {
		runs, err := s.d.Store.Runs(ctx, id)
		if err != nil {
			return st, on, err
		}
		if pr, ok := model.HeldPR(on, runs); ok && pr.PR > 0 && pr.Branch != "" {
			next.On, next.PR, next.Branch = id, pr.PR, pr.Branch
		}
	}
	if next.On == id {
		rec, ok, err := s.d.Store.GateRecord(ctx, id)
		if err != nil {
			return st, on, err
		}
		if ok && rec.Reading.Head != "" {
			next.Head = rec.Reading.Head
		}
	}
	if next == st {
		return st, on, nil
	}
	return next, on, s.saveStack(ctx, next)
}

func (s *Scheduler) saveStack(ctx context.Context, st model.RunStack) error {
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error { return tx.SetRunStack(ctx, st) })
}

// stackMerged reports whether on's PR has merged; a task marked done without a merge has not.
func (s *Scheduler) stackMerged(ctx context.Context, on model.Task) (bool, error) {
	if on.State != model.TaskDone {
		return on.State == model.TaskPostMerge, nil
	}
	_, ok, err := s.lastTaskEvent(ctx, on.ID, model.EventMerged)
	return ok, err
}

// stackLost reports whether on ended without a merge; a failed task fanind resumes by itself has not ended.
func (s *Scheduler) stackLost(ctx context.Context, on model.Task) (bool, error) {
	switch on.State {
	case model.TaskDone, model.TaskCanceled:
		return true, nil
	case model.TaskFailed:
	default:
		return false, nil
	}
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(timers, func(t store.Timer) bool {
		return t.TaskID == on.ID && t.Kind == TimerAutoResume
	}), nil
}

// orphanStack ends st and asks the owner once, in one transaction (SCENARIOS CH-87).
func (s *Scheduler) orphanStack(ctx context.Context, p config.Project, run model.Run, st model.RunStack,
	on model.Task) error {
	st.Ended = model.StackOrphaned
	return s.askOwnerWith(ctx, p, run, func(ctx context.Context, tx *store.Tx) (string, error) {
		if err := tx.SetRunStack(ctx, st); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s%s is %s and its PR #%d did not merge; this branch still holds its commits up to %s: "+
			"drop them and go on, or cancel this task too", StackOrphanDetail, on.ID, on.State, st.PR,
			model.ShortHead(st.Synced)), stackEvent(ctx, tx, st, model.StackStepOrphans, "")
	})
}
