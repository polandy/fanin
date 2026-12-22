package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// inTree runs work for st off the loop with its worktree and then apply on the loop, unless the task ended or its
// relation changed meanwhile; apply gets the relation as it is then.
func (s *Scheduler) inTree(ctx context.Context, p config.Project, task model.Task, run model.Run, st model.RunStack,
	work func(ctx context.Context, tree, branch string) error,
	apply func(ctx context.Context, cur model.RunStack, err error) error) {
	s.stacks.busy[st.TaskID] = true
	log := s.logFor(p.Name, st.TaskID, st.RunID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		tree, ok, err := s.treeFor(ctx, p, task, run.Hint)
		if err == nil && !ok {
			err = fmt.Errorf("%w: task %s has no worktree", ErrNoWorktrees, task.ID)
		}
		if err == nil {
			err = work(ctx, tree.Path, stackBranchOf(run, tree.Branch))
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.stacks.busy, st.TaskID)
			if ctx.Err() != nil {
				return
			}
			cur, ok, readErr := s.d.Store.RunStack(ctx, st.RunID)
			if readErr == nil && (!ok || cur.Ended != "" || s.gone(ctx, st.TaskID)) {
				return
			}
			if readErr == nil {
				readErr = apply(ctx, cur, err)
			}
			if readErr != nil {
				s.fail(ctx, fmt.Errorf("sched: sync the stacked task %s: %w", st.TaskID, readErr))
			}
		})
	})
}

// stackBranchOf is the branch run works on, else the one its worktree was made for.
func stackBranchOf(run model.Run, branch string) string {
	if run.Branch != "" {
		return run.Branch
	}
	return branch
}

// sharedFiles are the files of d both sides changed, or the move changed inside allowed.
func sharedFiles(d StackDiff, allowed []string) []string {
	var shared []string
	for _, f := range d.Moved {
		if slices.Contains(d.Touched, f) || slices.ContainsFunc(allowed, func(g string) bool { return scope.Match(g, f) }) {
			shared = append(shared, f)
		}
	}
	return shared
}

// stackNow reads whether run still is in one of states while its task runs.
func (s *Scheduler) stackNow(ctx context.Context, id model.RunID, states ...model.RunState) (model.Run, bool, error) {
	run, err := s.d.Store.Run(ctx, id)
	if err != nil {
		return run, false, err
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	return run, err == nil && task.State == model.TaskRunning && slices.Contains(states, run.State), err
}

// compareStack reads the predecessor's move against the worktree of a working run: a shared file or a failed read
// nudges the worker once for that head, else only the head is noted (SCENARIOS CH-80 to CH-82).
func (s *Scheduler) compareStack(ctx context.Context, p config.Project, task model.Task, run model.Run, st model.RunStack) {
	var d StackDiff
	s.stacks.checked[st.TaskID] = s.d.Clock.Now()
	s.inTree(ctx, p, task, run, st, func(ctx context.Context, tree, _ string) (err error) {
		d, err = s.d.stackWork().StackDiff(ctx, tree, st.Branch, st.Synced, st.Head)
		return err
	}, func(ctx context.Context, cur model.RunStack, err error) error {
		log := s.logFor(p.Name, st.TaskID, st.RunID)
		if err != nil {
			log.ErrorContext(ctx, stackCompareFailed, "on", st.On, "head", st.Head, "err", err)
		}
		cur, _, readErr := s.stackOnNow(ctx, cur)
		if readErr != nil {
			return readErr
		}
		now, live, readErr := s.stackNow(ctx, run.ID, model.RunWorking, model.RunStalled)
		switch {
		case readErr != nil:
			return readErr
		case err == nil && d.Contained:
			return s.stackSynced(ctx, cur, st.Head)
		case !live || cur.Head != st.Head || cur.Told == st.Head:
			return nil // the next step takes a newer head or the report; a told head is not told twice
		}
		cur.Told = st.Head
		if err := s.saveStack(ctx, cur); err != nil {
			return err
		}
		shared := sharedFiles(d, task.AllowedPaths)
		if err == nil && len(shared) == 0 {
			log.InfoContext(ctx, "sched: the predecessor moved in files the stacked task does not touch", "head", st.Head)
			return nil
		}
		return s.nudgeWith(ctx, p, now, prompt.NudgeStackSync, prompt.Vars{Hint: syncHint(cur, shared)}, nil, nil,
			withGoneHandover())
	})
}

// syncHint asks for a merge of the predecessor's newest head.
func syncHint(st model.RunStack, shared []string) string {
	hint := fmt.Sprintf("PR #%d of task %s moved to %s", st.PR, st.On, model.ShortHead(st.Head))
	if len(shared) > 0 {
		hint += " and changed files you share: " + strings.Join(shared, ", ")
	}
	return hint + fmt.Sprintf("; merge its branch into yours (`git fetch origin %s && git merge origin/%s`)", st.Branch, st.Branch)
}

// stackSynced records head as held by the stacked branch.
func (s *Scheduler) stackSynced(ctx context.Context, st model.RunStack, head string) error {
	st.Synced, st.Told = head, head
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunStack(ctx, st); err != nil {
			return err
		}
		return stackEvent(ctx, tx, st, model.StackSynced, "")
	})
}

// stackDone handles a finished run whose predecessor is still open. A branch behind it is sent back once per head to
// sync; else the report is accepted and waits for the merge. After that only a shared move sends it back (SCENARIOS
// CH-83, CH-84).
func (s *Scheduler) stackDone(ctx context.Context, p config.Project, task model.Task, run model.Run, st model.RunStack) error {
	if !st.Behind() {
		st.Done = st.Head
		return s.saveStack(ctx, st)
	}
	var d StackDiff
	s.inTree(ctx, p, task, run, st, func(ctx context.Context, tree, _ string) (err error) {
		d, err = s.d.stackWork().StackDiff(ctx, tree, st.Branch, st.Synced, st.Head)
		return err
	}, func(ctx context.Context, cur model.RunStack, err error) error {
		if err != nil {
			s.logFor(p.Name, st.TaskID, st.RunID).ErrorContext(ctx, stackCompareFailed, "on", st.On, "head", st.Head, "err", err)
		}
		cur, on, readErr := s.stackOnNow(ctx, cur)
		if readErr != nil {
			return readErr
		}
		now, reported, readErr := s.stackNow(ctx, run.ID, model.RunReported)
		if readErr != nil || !reported || !slices.Contains(predecessorOpen, on.State) {
			return readErr
		}
		if err == nil && d.Contained {
			cur.Done = st.Head
			return s.stackSynced(ctx, cur, st.Head)
		}
		if cur.Head != st.Head {
			return nil
		}
		shared := sharedFiles(d, task.AllowedPaths)
		if cur.SentBack == st.Head || (cur.Done != "" && err == nil && len(shared) == 0) {
			cur.Done, cur.Told = st.Head, st.Head
			return s.saveStack(ctx, cur)
		}
		cur.SentBack, cur.Told, cur.Done = st.Head, st.Head, ""
		return s.stackBack(ctx, p, now, cur, prompt.NudgeStackSync, syncHint(cur, shared), nil)
	})
	return nil
}

// stackBack stores st, sets its reported run working again and sends nudge.
func (s *Scheduler) stackBack(ctx context.Context, p config.Project, run model.Run, st model.RunStack, nudge prompt.Name,
	hint string, extra func(context.Context, *store.Tx) error) error {
	now := s.d.Clock.Now()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunStack(ctx, st); err != nil {
			return err
		}
		if extra != nil {
			if err := extra(ctx, tx); err != nil {
				return err
			}
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(nudge)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return err
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, nudge, prompt.Vars{Hint: hint}, nil, nil, withGoneHandover())
}

// stackHeld takes the report of a stacked run whose predecessor has not merged: no PR is opened or gated, the pass
// goes on with it (SCENARIOS CH-84).
func (s *Scheduler) stackHeld(ctx context.Context, run model.Run, res model.Result) (bool, error) {
	switch res.Kind {
	case model.ResultPushed, model.ResultCommitted, model.ResultDonePR:
	default:
		return false, nil
	}
	st, ok, err := s.d.Store.RunStack(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("sched: %w", err)
	}
	if !ok || st.Ended != "" {
		return false, nil
	}
	if st.Done != "" {
		st.Done = ""
		return true, s.saveStack(ctx, st)
	}
	return true, nil
}
