package sched

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify"
)

// EvidenceDirName is the directory of a run's verify evidence below its run directory; each attempt has its own below
// it.
const EvidenceDirName = "evidence"

var (
	// ErrRunEnv is a run environment fanind could not set up; the task pauses env_broken and no worker starts
	// (SCENARIOS VF-59).
	ErrRunEnv = errors.New("sched: run environment not set up")
	// ErrNoInstaller is a verify_run.maintain.setup with no Deps.Installer wired; it fails closed.
	ErrNoInstaller = errors.New("sched: no installer for verify_run.maintain.setup")
)

// Installer runs a project's verify_run.maintain.setup in a run's worktree.
type Installer interface {
	Install(ctx context.Context, p config.Project, worktree string) error
}

// CommandInstaller runs the setup through sh in the worktree, bounded by verify_run.maintain.setup_timeout.
type CommandInstaller struct{ Runner runtime.Runner }

// Install runs p's setup command in worktree.
func (c CommandInstaller) Install(ctx context.Context, p config.Project, worktree string) error {
	m := p.VerifyRun.Maintain
	if _, err := c.Runner.Run(ctx, runtime.Cmd{Argv: []string{"sh", "-c", m.Setup}, Dir: worktree,
		Timeout: m.SetupTimeout.Std()}); err != nil {
		return fmt.Errorf("sched: verify_run.maintain.setup %q of project %s in %s: %w; fix the command or the "+
			"project's dependencies", m.Setup, p.Name, worktree, err)
	}
	return nil
}

func isMaintain(task model.Task) bool { return slices.Contains(task.Labels, model.LabelVerifyMaintain) }

// maintainEnv creates a fresh evidence dir in a maintain run's directory and returns the session env naming it, as a
// verify run gets it; other runs get none.
func (s *Scheduler) maintainEnv(task model.Task, run model.Run) (map[string]string, error) {
	if !isMaintain(task) {
		return nil, nil
	}
	dir, err := verify.NewAttempt(filepath.Join(s.d.Files.RunDir(run.ID), EvidenceDirName))
	if err != nil {
		return nil, fmt.Errorf("%w: evidence dir of run %s: %w", ErrRunEnv, run.ID, err)
	}
	return map[string]string{verify.EvidenceEnv: dir}, nil
}

// maintainSetup runs the project's maintain setup in a maintain run's worktree before its worker starts.
func (s *Scheduler) maintainSetup(ctx context.Context, p config.Project, task model.Task, spec runtime.RunSpec) error {
	if !isMaintain(task) || p.VerifyRun == nil || p.VerifyRun.Maintain.Setup == "" {
		return nil
	}
	if s.d.Installer == nil {
		return fmt.Errorf("%w: %w: project %s sets it; wire Deps.Installer", ErrRunEnv, ErrNoInstaller, p.Name)
	}
	if err := s.d.Installer.Install(ctx, p, spec.Worktree); err != nil {
		return fmt.Errorf("%w: %w", ErrRunEnv, err)
	}
	return nil
}

// envBroken applies a worker's env_broken policy to a run whose environment fanind could not set up; a run that
// already ended stays.
func (s *Scheduler) envBroken(ctx context.Context, p config.Project, run model.Run, cause error) {
	s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: run environment not set up", "err", cause)
	err := func() error {
		cur, err := s.d.Store.Run(ctx, run.ID)
		if err != nil || cur.State.Terminal() {
			return err
		}
		task, err := s.d.Store.Task(ctx, run.TaskID)
		if err != nil {
			return err
		}
		return s.blocked(ctx, p, task, cur, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonEnvBroken,
			Text: cause.Error()})
	}()
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: record the env_broken setup of %s: %w", run.ID, err))
	}
}
