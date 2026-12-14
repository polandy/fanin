package sched

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/worktree"
)

// errUnowned marks a held branch whose worktree no other task of the project has.
var errUnowned = errors.New("sched: no other task owns the worktree")

// adoptHeld moves spec to the clean worktree held that has the branch of spec, registers it for the run and prepares
// it there. A dirty worktree, or one a live run of the task owns, keeps the refusal (SCENARIOS SP-35).
func (s *Scheduler) adoptHeld(ctx context.Context, p config.Project, spec *runtime.RunSpec,
	held *worktree.HeldError) error {
	if filepath.Clean(held.Holder) == filepath.Clean(p.Path) {
		return fmt.Errorf("%w: %s is the primary checkout of project %s, not a run's worktree; check out another "+
			"branch there", held, held.Holder, p.Name)
	}
	refuse := fmt.Errorf("%w: %s is not owned by another task; remove it with `git worktree remove %s` or let it "+
		"finish", held, held.Holder, held.Holder)
	runs, err := s.d.Store.Runs(ctx, spec.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", spec.TaskID, err)
	}
	for _, r := range runs {
		if r.ID != spec.RunID && !r.State.Terminal() {
			return fmt.Errorf("%w; run %s of the task is %s and may use it", held, r.ID, r.State)
		}
	}
	if err := s.d.Worktrees.Adoptable(ctx, p, held.Holder); err != nil {
		return fmt.Errorf("%w; adopting it failed: %w", refuse, err)
	}
	res := model.Resource{Kind: model.ResourceWorktree, Locator: held.Holder, Project: p.Name, TaskID: spec.TaskID,
		RunID: spec.RunID}
	if err := s.d.Store.RegisterResource(ctx, res); err != nil {
		return fmt.Errorf("sched: register the adopted worktree %s: %w", held.Holder, err)
	}
	spec.Worktree = held.Holder
	s.logFor(p.Name, spec.TaskID, spec.RunID).InfoContext(ctx, "sched: adopted the worktree that has the branch",
		"worktree", held.Holder, "branch", held.Branch)
	return s.d.Worktrees.Prepare(ctx, p, worktree.Tree{Path: held.Holder, Branch: spec.Branch, Adopt: spec.Adopt})
}
