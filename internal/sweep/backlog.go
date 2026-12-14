package sweep

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// The values of an Entry.
const (
	// StateOrphan is the state of a worktree no task owns.
	StateOrphan   = "orphan"
	PushedYes     = "yes"
	PushedNo      = "no"
	PushedUnknown = "unknown"
)

// The git program and the porcelain keys of `git worktree list`.
const (
	gitProgram  = "git"
	remoteRef   = "refs/remotes/origin/"
	headsRef    = "refs/heads/"
	keyWorktree = "worktree "
	keyBranch   = "branch "
	notAncestor = 1
	keyDetached = "detached"
)

// DetachedBranch is the Branch of a worktree on a detached HEAD.
const DetachedBranch = "(detached)"

// LeftoverBranch is the Branch of a directory in worktree_dir that git no longer lists as a worktree.
const LeftoverBranch = "(leftover)"

// Entry is one linked worktree of a project.
type Entry struct {
	Project string
	Path    string
	Branch  string
	State   string
	Pushed  string
}

// StateOf is the state of the task that owns the worktree at path; false when no task does.
type StateOf func(ctx context.Context, p config.Project, path string) (model.TaskState, bool, error)

// Backlog lists worktrees without changing anything.
type Backlog struct {
	Runner  runtime.Runner
	StateOf StateOf
}

// List returns the linked worktrees of p in git's order. It reads the local origin refs and fetches nothing, so
// Pushed is as fresh as the last fetch; a worktree git cannot judge is PushedUnknown.
func (b Backlog) List(ctx context.Context, p config.Project) ([]Entry, error) {
	out, err := b.git(ctx, p.Path, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var entries []Entry
	listed := map[string]bool{filepath.Clean(p.Path): true}
	var path string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, keyWorktree):
			path = filepath.Clean(strings.TrimPrefix(line, keyWorktree))
			listed[path] = true
		case (strings.HasPrefix(line, keyBranch) || line == keyDetached) && path != "":
			branch := DetachedBranch
			if line != keyDetached {
				branch = strings.TrimPrefix(strings.TrimPrefix(line, keyBranch), headsRef)
			}
			if path != filepath.Clean(p.Path) {
				e, err := b.entry(ctx, p, path, branch)
				if err != nil {
					return nil, err
				}
				entries = append(entries, e)
			}
			path = ""
		}
	}
	left, err := b.leftovers(ctx, p, listed)
	return append(entries, left...), err
}

// leftovers lists the directories of p's worktree_dir named like its worktrees that git does not list.
func (b Backlog) leftovers(ctx context.Context, p config.Project, listed map[string]bool) ([]Entry, error) {
	if p.WorktreeDir == "" {
		return nil, nil
	}
	dirs, err := os.ReadDir(p.WorktreeDir)
	if err != nil {
		return nil, fmt.Errorf("sweep: read worktree_dir %s: %w; create it or fix the project's worktree_dir",
			p.WorktreeDir, err)
	}
	var out []Entry
	for _, d := range dirs {
		path := filepath.Join(p.WorktreeDir, d.Name())
		if !d.IsDir() || listed[path] || !strings.HasPrefix(d.Name(), filepath.Base(p.Path)+"-") {
			continue
		}
		state, owned, err := b.StateOf(ctx, p, path)
		if err != nil {
			return nil, fmt.Errorf("sweep: find the task of %s: %w", path, err)
		}
		e := Entry{Project: p.Name, Path: path, Branch: LeftoverBranch, State: StateOrphan, Pushed: PushedUnknown}
		if owned {
			e.State = string(state)
		}
		out = append(out, e)
	}
	return out, nil
}

func (b Backlog) entry(ctx context.Context, p config.Project, path, branch string) (Entry, error) {
	state, owned, err := b.StateOf(ctx, p, path)
	if err != nil {
		return Entry{}, fmt.Errorf("sweep: find the task of %s: %w", path, err)
	}
	e := Entry{Project: p.Name, Path: path, Branch: branch, State: StateOrphan, Pushed: PushedUnknown}
	if owned {
		e.State = string(state)
	}
	if branch == DetachedBranch {
		return e, nil
	}
	_, err = b.git(ctx, path, "merge-base", "--is-ancestor", "HEAD", remoteRef+branch)
	var exit *runtime.ExitError
	switch {
	case err == nil:
		e.Pushed = PushedYes
	case errors.As(err, &exit) && exit.Code == notAncestor:
		e.Pushed = PushedNo
	}
	return e, nil
}

func (b Backlog) git(ctx context.Context, dir string, args ...string) (string, error) {
	res, err := b.Runner.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram, "-C", dir}, args...),
		Timeout: runtime.GitLimit(args...)})
	if err != nil {
		return "", fmt.Errorf("sweep: git %s in %s: %w", strings.Join(args, " "), dir, err)
	}
	return string(res.Stdout), nil
}

// Source reads the tasks and runs of a project; *store.Store is the real one.
type Source interface {
	ProjectTasks(ctx context.Context, project string) ([]model.Task, error)
	Runs(ctx context.Context, task model.TaskID) ([]model.Run, error)
}

// WorktreeOf names the worktree of a run of a task; sched.WorktreeOf is the real one.
type WorktreeOf func(ctx context.Context, p config.Project, task model.Task, hint string) (string, bool, error)

// StateFromStore finds the owner of a worktree among the tasks of the project, through of.
func StateFromStore(src Source, of WorktreeOf) StateOf {
	return func(ctx context.Context, p config.Project, path string) (model.TaskState, bool, error) {
		tasks, err := src.ProjectTasks(ctx, p.Name)
		if err != nil {
			return "", false, fmt.Errorf("read the tasks of %s: %w", p.Name, err)
		}
		for _, t := range tasks {
			runs, err := src.Runs(ctx, t.ID)
			if err != nil {
				return "", false, fmt.Errorf("read the runs of %s: %w", t.ID, err)
			}
			for _, run := range runs {
				tree, ok, err := of(ctx, p, t, run.Hint)
				if err != nil {
					return "", false, fmt.Errorf("resolve the worktree of %s: %w", t.ID, err)
				}
				if ok && filepath.Clean(tree) == filepath.Clean(path) {
					return t.State, true, nil
				}
			}
		}
		return "", false, nil
	}
}
