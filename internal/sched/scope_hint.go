package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	// ScopeHintNudges is how many nudge-scope-hint a task gets; a report that still names only its scope after them is
	// handled as any other blocked report (SCENARIOS SC-59).
	ScopeHintNudges = 3
	// anyFile is the hint of a nudge without named files.
	anyFile = "any file the task needs"
)

// scopeIsHint reads the current config: a reload may have changed the mode since a caller took its project. It
// returns the project and whether allowed_paths of task id are only a hint in it (SCENARIOS SC-59).
func (s *Scheduler) scopeIsHint(ctx context.Context, id model.TaskID) (config.Project, bool, error) {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return config.Project{}, false, fmt.Errorf("sched: read task %s for its scope mode: %w", id, err)
	}
	p, ok := s.project(task.Project)
	return p, ok && p.ScopeAdvises(task), nil
}

// asHint goes on as w.hinted says when allowed_paths of run's task are only a hint; it reports whether it did.
func (s *Scheduler) asHint(ctx context.Context, run model.Run, w widening) (bool, error) {
	p, hint, err := s.scopeIsHint(ctx, run.TaskID)
	if err != nil || !hint {
		return false, err
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: files outside allowed_paths pass, the list is a hint",
		"paths", w.files)
	return true, w.hinted(ctx, p)
}

// goOnHinted sends a blocked run back to work on files outside its hint; a run that keeps reporting them is handled as
// any other blocked report, and so is a missing secret at once (SCENARIOS SC-59).
func (s *Scheduler) goOnHinted(ctx context.Context, p config.Project, run model.Run, files []string) error {
	n, err := s.nudgesOf(ctx, run.TaskID, prompt.NudgeScopeHint)
	if err != nil {
		return err
	}
	if run.Result != nil && (n >= ScopeHintNudges || run.Result.Reason == model.ReasonNeedsSecret) {
		return s.blockAnalysis(ctx, p, run, blockedCause(run.Result.Reason), run.Result.Text)
	}
	return s.nudgeOn(ctx, p, run, prompt.NudgeScopeHint, hintFiles(files))
}

func hintFiles(files []string) string { return cmp.Or(strings.Join(files, ", "), anyFile) }

// hintScopes closes, once after a start and after each reload, the open scope questions of every task whose
// allowed_paths are now only a hint; a failed pass runs again (SCENARIOS SC-60).
func (s *Scheduler) hintScopes(ctx context.Context) error {
	if s.hintsRead {
		return nil
	}
	if slices.ContainsFunc(s.projects, func(p config.Project) bool { return p.ScopeMode == config.ScopeAdvise }) {
		qs, err := s.d.Store.OpenQuestions(ctx)
		if err != nil {
			return fmt.Errorf("sched: read the open questions for the scope mode: %w", err)
		}
		for _, q := range qs {
			if !owner.OnlyScope(q) {
				continue
			}
			_, hint, err := s.scopeIsHint(ctx, q.TaskID)
			if err != nil {
				return err
			}
			if !hint {
				continue
			}
			if err := s.closeHinted(ctx, q.TaskID); err != nil {
				return err
			}
		}
	}
	s.hintsRead = true
	return nil
}

// closeHinted closes the open scope questions of task id as superseded and resumes it.
func (s *Scheduler) closeHinted(ctx context.Context, id model.TaskID) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return owner.SupersedeScopeTx(ctx, tx, id)
	})
	if err != nil {
		return fmt.Errorf("sched: close the scope questions of %s: %w", id, err)
	}
	s.d.Log.InfoContext(ctx, "sched: scope question superseded, allowed_paths is a hint", "task_id", string(id))
	return nil
}

// fenceKept reports whether task keeps the fence of a project that gave it up, so fanind never widens it (SC-61).
func (s *Scheduler) fenceKept(task model.Task) bool {
	p, ok := s.project(task.Project)
	return ok && p.ScopeMode == config.ScopeAdvise && task.Fenced()
}

// hintedDone is w.done unless the paths became a hint while the widening was weighed off the loop.
func (s *Scheduler) hintedDone(ctx context.Context, run model.Run, w widening, refusal scope.Refusal) error {
	if took, err := s.asHint(ctx, run, w); took || err != nil {
		return err
	}
	return w.done(ctx, refusal)
}
