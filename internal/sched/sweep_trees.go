package sched

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// ErrNotOwned marks a worktree_dir directory no task of the project owns; the reaper skips it (SCENARIOS SW-18).
var ErrNotOwned = errors.New("skipped: not owned by any task; the reaper removes only worktrees of its own tasks")

// sweepTrees removes the directories of a project's worktree_dir that belong to a done or canceled task, on each
// reconcile pass, so the first pass after a start and the pass after a task ends both clean up. A directory no task
// owns (another tool's worktree) is never removed, only reported once (SCENARIOS SW-18). Only this host is swept: the
// directory of a remote project just for its tasks that ran here, and no task that ran elsewhere counts (LD-14).
func (s *Scheduler) sweepTrees(ctx context.Context) {
	if s.d.Worktrees == nil {
		return
	}
	for _, p := range s.projects {
		dir := p.OnHost(config.HostLocal).WorktreeDir
		if dir == "" {
			continue
		}
		if err := s.sweepProject(ctx, p); err != nil {
			s.d.Log.With("project", p.Name).WarnContext(ctx, "sched: reaper: sweep the worktree dir",
				"dir", dir, "err", err)
		}
	}
}

func (s *Scheduler) sweepProject(ctx context.Context, p config.Project) error {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return fmt.Errorf("read the tasks of %s: %w", p.Name, err)
	}
	here := func(t model.Task) bool { return !isRemote(OnTaskHost(p, t)) }
	if isRemote(p) && !slices.ContainsFunc(tasks, here) {
		return nil
	}
	local := p.OnHost(config.HostLocal)
	entries, err := os.ReadDir(local.WorktreeDir)
	if err != nil {
		return fmt.Errorf("read worktree_dir %s: %w; create it or fix the project's worktree_dir", local.WorktreeDir, err)
	}
	for _, e := range entries {
		if !e.IsDir() || !s.isTreeOf(local, e.Name()) {
			continue
		}
		s.reapScans++
		dir := filepath.Join(local.WorktreeDir, e.Name())
		var owner model.TaskID
		keep := false
		for _, t := range tasks {
			if worktree.Owns(worktree.Prefix(local, string(t.ID)), dir) {
				owner = t.ID
				keep = keep || !t.State.Terminal() || !here(t)
			}
		}
		if keep {
			continue
		}
		if owner == "" {
			s.sweepKept(ctx, p, "", dir, ErrNotOwned)
			continue
		}
		if err := s.d.Worktrees.Remove(ctx, local, dir); err != nil {
			s.sweepKept(ctx, p, owner, dir, err)
			continue
		}
		delete(s.sweepErr, dir)
	}
	return nil
}

// isTreeOf says whether a directory name looks like a worktree of p: <repo>-<something>, and not of a project whose
// repo name extends p's.
func (s *Scheduler) isTreeOf(p config.Project, name string) bool {
	base := filepath.Base(p.Path) + "-"
	if !strings.HasPrefix(name, base) {
		return false
	}
	for _, o := range s.projects {
		ob := filepath.Base(o.OnHost(config.HostLocal).Path) + "-"
		if o.Name != p.Name && len(ob) > len(base) && strings.HasPrefix(ob, base) && strings.HasPrefix(name, ob) {
			return false
		}
	}
	return true
}

// sweepKept reports a directory the sweep cannot remove as one resource_kept event per distinct failure.
// It remembers the last failure per directory in sweepErr.
func (s *Scheduler) sweepKept(ctx context.Context, p config.Project, task model.TaskID, dir string, cause error) {
	log := s.d.Log.With("project", p.Name, "task_id", string(task))
	log.WarnContext(ctx, "sched: reaper kept a worktree directory", "dir", dir, "err", cause)
	if s.sweepErr[dir] == cause.Error() {
		return
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventResourceKept, Project: p.Name, TaskID: task,
			Detail: fmt.Sprintf("worktree %s stays: %v", dir, cause)})
		return err
	})
	if err != nil {
		log.ErrorContext(ctx, "sched: reaper: record the kept directory", "dir", dir, "err", err)
		return
	}
	if s.sweepErr == nil {
		s.sweepErr = map[string]string{}
	}
	s.sweepErr[dir] = cause.Error()
}
