package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// verifyRed records the suspect test and nudges a PR worker on, else parks the task behind the test's open fix task
// or pauses it, unless the red is the PR's own or a gap
// of its branch (SCENARIOS BR-2, BR-5, BR-15, BR-18, CH-117).
func (s *Scheduler) verifyRed(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) error {
	if pending, ok := s.reserveGaps[run.ID]; ok && pending.Same(res) {
		return nil
	}
	if took, err := s.ownRedInScope(ctx, p, task, run, res); took || err != nil {
		return err
	}
	if took, err := s.gapRed(ctx, p, task, run, res); took || err != nil {
		return err
	}
	return s.suspectRed(ctx, p, task, run, res)
}

// suspectRed is verifyRed for a red that is neither the PR's own nor a gap of its branch.
func (s *Scheduler) suspectRed(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) error {
	key := model.SuspectKey(res.Test)
	n, err := s.nudgesOf(ctx, task.ID, prompt.NudgeVerifyRed)
	if err != nil {
		return err
	}
	nudge := task.Shape == model.ShapePR && n < VerifyRedNudges
	own, err := s.untracked(ctx, p, task, run, key)
	if err != nil {
		return err
	}
	if own {
		return s.faninFileRed(ctx, p, run, key, res.Text, nudge)
	}
	var fix model.TaskID
	var live []model.TaskID
	now := s.d.Clock.Now()
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if fix, err = s.queueSuspectFix(ctx, tx, p, run, key, "", ""); err != nil {
			return err
		}
		if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: p.Name, Test: key, TaskID: run.TaskID,
			RunID: run.ID, FixTask: fix}); err != nil {
			return err
		}
		if !nudge {
			live, err = liveSuspectFix(ctx, tx, p.Name, key)
			return err
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(prompt.NudgeVerifyRed)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: record suspect test %s of %s: %w", key, run.TaskID, err)
	}
	if !nudge {
		if parked, err := s.parkBehindFix(ctx, p, task, run, live, key); parked || err != nil {
			return err
		}
		detail := PausedDetail + run.Worker.Agent + ": " + verifyRedDetail + key + ": " + res.Text
		_, err := s.toOwnerWith(ctx, p, run, model.TaskPaused, model.StopOther, nil,
			func(ctx context.Context, tx *store.Tx) (string, error) {
				return detail, tx.AddSuspectWait(ctx, p.Name, key, run.TaskID)
			})
		return err
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, prompt.NudgeVerifyRed, prompt.Vars{Hint: key}, nil, nil)
}

// untracked reports whether git does not track path in the run's worktree: a file fanin or the machine put there, never
// a project test. Without a worktree or a TrackedFiles branch work the path counts as the project's (SCENARIOS VF-57).
func (s *Scheduler) untracked(ctx context.Context, p config.Project, task model.Task, run model.Run,
	path string) (bool, error) {
	tf, ok := s.d.Branches.(TrackedFiles)
	if !ok {
		return false, nil
	}
	tree, has, err := s.treeFor(ctx, p, task, run.Hint)
	if err != nil || !has {
		return false, err
	}
	tracked, err := tf.Tracked(ctx, tree.Path, path)
	if err != nil {
		return false, fmt.Errorf("sched: is %s tracked in %s: %w", path, tree.Path, err)
	}
	return !tracked, nil
}

// faninFileRed handles a verify_red_outside_diff naming a path git does not track: no suspect test and no project
// fix task, the path is named as fanin's own file; the worker is nudged once, then the owner is told.
func (s *Scheduler) faninFileRed(ctx context.Context, p config.Project, run model.Run, path, text string,
	nudge bool) error {
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx,
		"sched: red path is untracked, fanin's own file; no project task", "path", path)
	if !nudge {
		detail := PausedDetail + run.Worker.Agent + ": " + faninFileDetail + path + ": " + text
		return s.toOwner(ctx, p, run, model.TaskPaused, model.StopOther, detail)
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(prompt.NudgeVerifyRed)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, s.d.Clock.Now(), TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: nudge %s past untracked %s: %w", run.TaskID, path, err)
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, prompt.NudgeVerifyRed, prompt.Vars{Hint: path}, nil, nil)
}
