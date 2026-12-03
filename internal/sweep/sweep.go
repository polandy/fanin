// Package sweep removes what a finished task leaves behind a week later: its clean, pushed worktree and its run
// directories (SCENARIOS SW-1 to SW-4), and lists the worktrees of a host for the owner (SW-5).
package sweep

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/worktree"
)

// How long a done or canceled task keeps its worktree and logs, and how often the sweep looks.
const (
	RetainFor = 7 * 24 * time.Hour
	Interval  = time.Hour
)

// Source reads the tasks and runs of a project; *store.Store is the real one.
type Source interface {
	ProjectTasks(ctx context.Context, project string) ([]model.Task, error)
	Runs(ctx context.Context, task model.TaskID) ([]model.Run, error)
}

// Releaser removes a clean, pushed worktree and its local branch; *worktree.Maker is the real one.
type Releaser interface {
	Release(ctx context.Context, p config.Project, path, branch string) error
}

// WorktreeOf names the worktree of a run of a task; sched.WorktreeOf is the real one.
type WorktreeOf func(p config.Project, task model.Task, hint string) (string, bool)

// Sweeper sweeps the worktrees and run directories of finished tasks.
type Sweeper struct {
	Store     Source
	Worktrees Releaser
	Clock     clock.Clock
	Log       *slog.Logger
	// RunsDir holds one directory per run; empty leaves the logs alone.
	RunsDir    string
	Retain     time.Duration
	WorktreeOf WorktreeOf
}

// Sweep handles every done or canceled task of the projects that last changed at least Retain ago. A worktree that
// is dirty or unpushed stays with a warning; every other failure is joined and returned after the rest was tried.
func (s Sweeper) Sweep(ctx context.Context, projects []config.Project) error {
	var errs []error
	for _, p := range projects {
		tasks, err := s.Store.ProjectTasks(ctx, p.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("sweep: read the tasks of %s: %w", p.Name, err))
			continue
		}
		for _, t := range tasks {
			if !s.due(t) {
				continue
			}
			if err := s.task(ctx, p, t); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (s Sweeper) due(t model.Task) bool {
	return (t.State == model.TaskDone || t.State == model.TaskCanceled) &&
		s.Clock.Now().Sub(t.UpdatedAt) >= s.Retain
}

func (s Sweeper) task(ctx context.Context, p config.Project, t model.Task) error {
	runs, err := s.Store.Runs(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("sweep: read the runs of %s: %w", t.ID, err)
	}
	var errs []error
	for _, run := range runs {
		if err := s.release(ctx, p, t, run); err != nil {
			errs = append(errs, err)
		}
		if s.RunsDir == "" {
			continue
		}
		dir := filepath.Join(s.RunsDir, string(run.ID))
		if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, fmt.Errorf("sweep: remove the run directory %s of %s: %w; remove it by hand", dir,
				t.ID, err))
		}
	}
	return errors.Join(errs...)
}

// release removes the run's worktree when it still exists; a dirty or unpushed one stays with a warning.
func (s Sweeper) release(ctx context.Context, p config.Project, t model.Task, run model.Run) error {
	path, ok := s.WorktreeOf(p, t, run.Hint)
	if !ok || run.Branch == "" {
		return nil
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("sweep: look at %s of %s: %w", path, t.ID, err)
	}
	err := s.Worktrees.Release(ctx, p, path, run.Branch)
	switch {
	case errors.Is(err, worktree.ErrDirty), errors.Is(err, worktree.ErrUnpushed):
		s.warn(ctx, p, t, run, "sweep: a finished task's worktree stays, push or discard its changes",
			slog.String("worktree", path), slog.Any("error", err))
		return nil
	case err != nil:
		return fmt.Errorf("sweep: release %s of %s task %s: %w", path, t.State, t.ID, err)
	}
	s.logger().InfoContext(ctx, "sweep: removed a finished task's worktree", "project", p.Name, "task_id", t.ID,
		"run_id", run.ID, "worktree", path)
	return nil
}

func (s Sweeper) warn(ctx context.Context, p config.Project, t model.Task, run model.Run, msg string, attrs ...slog.Attr) {
	args := []any{"project", p.Name, "task_id", t.ID, "run_id", run.ID}
	for _, a := range attrs {
		args = append(args, a)
	}
	s.logger().WarnContext(ctx, msg, args...)
}

func (s Sweeper) logger() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// Run sweeps now and then every Interval until ctx ends; a failed sweep is logged and tried again next time.
// projects is read before every sweep, so a reloaded project set is swept from the next one on.
func (s Sweeper) Run(ctx context.Context, projects func() []config.Project) {
	for {
		if err := s.Sweep(ctx, projects()); err != nil && ctx.Err() == nil {
			s.logger().ErrorContext(ctx, "sweep: some finished tasks were not cleaned up", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.Clock.After(Interval):
		}
	}
}
