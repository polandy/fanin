package sched

import (
	"cmp"
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/worktree"
)

// treeFor is treeOf with the path the task's open worktree was registered at: a worktree_dir change reaches new
// tasks only (SCENARIOS SP-12). A task without an open worktree takes the path from the current config.
func (s *Scheduler) treeFor(ctx context.Context, p config.Project, task model.Task, hint string) (worktree.Tree, bool, error) {
	return registeredTree(ctx, s.d.Store, p, task, hint)
}

// OpenSource lists the open resources of a project; *store.Store is the real one.
type OpenSource interface {
	OpenResources(ctx context.Context, project string) ([]model.Resource, error)
}

// registeredTree is the one resolver of spawn, guard and verify: treeOf with the registered worktree path.
func registeredTree(ctx context.Context, src OpenSource, p config.Project, task model.Task, hint string) (worktree.Tree, bool, error) {
	tree, ok := treeOf(p, task, hint)
	if !ok {
		return tree, false, nil
	}
	open, err := src.OpenResources(ctx, p.Name)
	if err != nil {
		return worktree.Tree{}, false, fmt.Errorf("sched: read the open worktrees of %s for task %s: %w", p.Name, task.ID, err)
	}
	for i := len(open) - 1; i >= 0; i-- {
		if r := open[i]; r.Kind == model.ResourceWorktree && r.TaskID == task.ID {
			tree.Path = r.Locator
			break
		}
	}
	return tree, true, nil
}

// WorktreeOf resolves the worktree path of a run of task with hint through src, false for a run without one
// (fanin_verify, AW-20). It is the path spawn uses, so guard and verify never run git in a stale directory.
func WorktreeOf(src OpenSource) func(ctx context.Context, p config.Project, task model.Task, hint string) (string, bool, error) {
	return func(ctx context.Context, p config.Project, task model.Task, hint string) (string, bool, error) {
		tree, ok, err := registeredTree(ctx, src, p, task, hint)
		return tree.Path, ok, err
	}
}

// treeOf names the worktree of a run of task, from its hint, else its title; an opencode run has none, as it works
// in a sandbox clone (SCENARIOS SP-12).
func treeOf(p config.Project, task model.Task, hint string) (worktree.Tree, bool) {
	if cmp.Or(task.WorkerKind, p.WorkerKind) == intake.KindOpencode {
		return worktree.Tree{}, false
	}
	tree := worktree.For(p, string(task.ID), task.Shape != model.ShapePR, cmp.Or(hint, task.Title))
	if task.Branch != "" {
		tree.Branch, tree.Adopt = task.Branch, true
	}
	return tree, true
}
