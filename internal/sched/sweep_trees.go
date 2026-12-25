package sched

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// ErrNotOwned marks a worktree_dir directory no task of the project owns; the reaper skips it (SCENARIOS SW-18).
var ErrNotOwned = errors.New("skipped: not owned by any task; the reaper removes only worktrees of its own tasks")

// treeDir is one project's local worktree_dir with the directory names read there.
type treeDir struct {
	p     config.Project
	names []string
	err   error
}

// sweepItem is one directory of project's worktree_dir a finished task may own.
type sweepItem struct {
	project, dir string
}

// sweepTrees removes the directories of a project's worktree_dir that belong to a done or canceled task, at the end of
// each reaper pass, so the first pass after a start and the pass after a task ends both clean up. A directory no task
// owns (another tool's worktree) is never removed, only reported once (SCENARIOS SW-18). Only this host is swept: the
// directory of a remote project just for its tasks that ran here, and no task that ran elsewhere counts (LD-14). The
// directories are read and removed off the loop (SCENARIOS SW-25).
func (s *Scheduler) sweepTrees(ctx context.Context) {
	dirs := s.treeDirs(ctx)
	if len(dirs) == 0 || s.stopping() {
		s.reapPassed(ctx)
		return
	}
	s.goCounted(ctx, s.d.Log, func(ctx context.Context) {
		for i := range dirs {
			dirs[i].read()
		}
		s.post(ctx, func(ctx context.Context) { s.sweepNext(ctx, s.sweepScan(ctx, dirs)) })
	})
}

// treeDirs lists the scheduled projects with a worktree_dir on this host to sweep.
func (s *Scheduler) treeDirs(ctx context.Context) []treeDir {
	if s.d.Worktrees == nil {
		return nil
	}
	var out []treeDir
	for _, p := range s.projects {
		if p.OnHost(config.HostLocal).WorktreeDir == "" {
			continue
		}
		if isRemote(p) {
			tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
			if err != nil {
				s.sweepUnread(ctx, p, fmt.Errorf("read the tasks of %s: %w", p.Name, err))
				continue
			}
			if !slices.ContainsFunc(tasks, func(t model.Task) bool { return ranHere(p, t) }) {
				continue
			}
		}
		out = append(out, treeDir{p: p})
	}
	return out
}

// ranHere says whether t's worktrees are on this host.
func ranHere(p config.Project, t model.Task) bool { return !isRemote(OnTaskHost(p, t)) }

// read lists the directories below d's worktree_dir.
func (d *treeDir) read() {
	dir := d.p.OnHost(config.HostLocal).WorktreeDir
	entries, err := os.ReadDir(dir)
	if err != nil {
		d.err = fmt.Errorf("read worktree_dir %s: %w; create it or fix the project's worktree_dir", dir, err)
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			d.names = append(d.names, e.Name())
		}
	}
}

func (s *Scheduler) sweepUnread(ctx context.Context, p config.Project, err error) {
	s.d.Log.With("project", p.Name).WarnContext(ctx, "sched: reaper: sweep the worktree dir",
		"dir", p.OnHost(config.HostLocal).WorktreeDir, "err", err)
}

// sweepScan picks the directories of dirs that are due, reports those no task owns and forgets the failures of those
// that are gone.
func (s *Scheduler) sweepScan(ctx context.Context, dirs []treeDir) []sweepItem {
	var due []sweepItem
	for _, d := range dirs {
		if d.err != nil {
			s.sweepUnread(ctx, d.p, d.err)
			continue
		}
		tasks, err := s.d.Store.ProjectTasks(ctx, d.p.Name)
		if err != nil {
			s.sweepUnread(ctx, d.p, fmt.Errorf("read the tasks of %s: %w", d.p.Name, err))
			continue
		}
		local := d.p.OnHost(config.HostLocal)
		maps.DeleteFunc(s.reaper.trees, func(dir string, _ reapRetry) bool {
			return filepath.Dir(dir) == filepath.Clean(local.WorktreeDir) && !slices.Contains(d.names, filepath.Base(dir))
		})
		for _, name := range d.names {
			if !s.isTreeOf(local, name) {
				continue
			}
			s.reapScans++
			dir := filepath.Join(local.WorktreeDir, name)
			owners, keep := treeOwners(d.p, dir, tasks)
			switch {
			case len(owners) == 0:
				s.sweepKept(ctx, d.p, "", dir, ErrNotOwned)
			case !keep && !s.reaper.trees[dir].waits(s.d.Clock.Now()):
				due = append(due, sweepItem{project: d.p.Name, dir: dir})
			}
		}
	}
	return due
}

// treeOwners lists the tasks of p that own the local directory dir; keep says that one of them is not over or ran
// elsewhere.
func treeOwners(p config.Project, dir string, tasks []model.Task) (owners []model.Task, keep bool) {
	local := p.OnHost(config.HostLocal)
	for _, t := range tasks {
		if worktree.Owns(worktree.Prefix(local, string(t.ID)), dir) {
			owners = append(owners, t)
			keep = keep || !t.State.Terminal() || !ranHere(p, t)
		}
	}
	return owners, keep
}

// sweepNext removes the next directory of due off the loop; the pass ends after the last one.
func (s *Scheduler) sweepNext(ctx context.Context, due []sweepItem) {
	for i, it := range due {
		if s.stopping() {
			break
		}
		p, owners, ok := s.sweepAgain(ctx, it)
		if !ok {
			continue
		}
		claim := &reapClaim{project: p.Name, kind: model.ResourceWorktree, locators: []string{it.dir}}
		for _, t := range owners {
			claim.tasks = append(claim.tasks, t.ID)
		}
		local, owner := p.OnHost(config.HostLocal), owners[len(owners)-1].ID
		s.removeOff(ctx, claim, func(ctx context.Context) error { return s.d.Worktrees.Remove(ctx, local, it.dir) },
			func(ctx context.Context, err error) {
				if err != nil {
					s.sweepKept(ctx, p, owner, it.dir, err)
					return
				}
				delete(s.reaper.trees, it.dir)
			},
			func(ctx context.Context) { s.sweepNext(ctx, due[i+1:]) })
		return
	}
	s.reapPassed(ctx)
}

// sweepAgain reads the owners of the directory of it again right before the removal; ok is false when one of them
// started again or still has work to save (SCENARIOS SW-26, SP-42).
func (s *Scheduler) sweepAgain(ctx context.Context, it sweepItem) (config.Project, []model.Task, bool) {
	p, ok := s.project(it.project)
	if !ok {
		return p, nil, false
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		s.sweepUnread(ctx, p, fmt.Errorf("read the tasks of %s: %w", p.Name, err))
		return p, nil, false
	}
	owners, keep := treeOwners(p, it.dir, tasks)
	if keep || len(owners) == 0 {
		return p, nil, false
	}
	for _, t := range owners {
		held, err := s.salvageHeld(ctx, p, t)
		if err != nil {
			s.sweepUnread(ctx, p, fmt.Errorf("read the salvage of %s: %w", t.ID, err))
		}
		if err != nil || held {
			return p, nil, false
		}
	}
	return p, owners, true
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

// sweepKept puts the next try of a directory the sweep cannot remove off, and logs and reports each distinct failure
// once as a resource_kept event.
func (s *Scheduler) sweepKept(ctx context.Context, p config.Project, task model.TaskID, dir string, cause error) {
	prev := s.reaper.trees[dir]
	next := prev.again(s.reaper.began, config.HostLocal, cause.Error())
	if errors.Is(cause, ErrNotOwned) {
		next.pause, next.at = 0, time.Time{} // no try: a later owner's is due at once
	}
	if prev.cause == next.cause {
		s.reaper.trees[dir] = next
		return
	}
	log := s.d.Log.With("project", p.Name, "task_id", string(task))
	log.WarnContext(ctx, "sched: reaper kept a worktree directory", "dir", dir, "err", cause)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventResourceKept, Project: p.Name, TaskID: task,
			Detail: fmt.Sprintf("worktree %s stays: %v", dir, cause)})
		return err
	})
	if err != nil {
		log.ErrorContext(ctx, "sched: reaper: record the kept directory", "dir", dir, "err", err)
		next.cause = prev.cause
	}
	s.reaper.trees[dir] = next
}
