// Package cleanup removes what a merged PR leaves behind: its remote branch on the forge, its worktree and local
// branch through the reaper's removal, and its copy in a remote project's mirror (SCENARIOS MG-7, RH-26).
package cleanup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// The git program and the remote it works against.
const (
	gitProgram = "git"
	remote     = "origin"
)

// ErrStepFailed matches a cleanup step that git refused, such as removing a dirty worktree.
var ErrStepFailed = errors.New("cleanup: step failed")

// Forge reads a PR's head branch and deletes a branch on the project's forge; cmd/fanind's forges is the real one.
type Forge interface {
	HeadBranch(ctx context.Context, p config.Project, pr int) (string, error)
	DeleteBranch(ctx context.Context, p config.Project, branch string) error
}

// Releaser removes the worktree and local branches a task registered; sched.Remover is the real one.
type Releaser interface {
	ReleaseTask(ctx context.Context, p config.Project, task model.TaskID) error
}

// Cleaner cleans up after merged PRs through a runner, a forge and the reaper's removal.
type Cleaner struct {
	r   runtime.Runner
	f   Forge
	rel Releaser
	// Mirror is the mirror of a remote project, nil for a local one.
	Mirror *Mirror
}

// Mirror is the control-side mirror that holds a copy of each run branch below Prefix (SCENARIOS RH-26).
type Mirror struct {
	// Runner runs git on the control host.
	Runner runtime.Runner
	Dir    string
	Prefix string
}

// New returns a Cleaner that runs git through r, talks to the forge through f and removes trees through rel.
func New(r runtime.Runner, f Forge, rel Releaser) *Cleaner { return &Cleaner{r: r, f: f, rel: rel} }

// Cleanup deletes the head branch of merged PR pr on the forge, releases the resources of its task through the
// reaper's removal, prunes the remote refs and deletes the mirror's copy of the branch. A remote branch the forge no longer has is done; every other failed
// step is reported in the joined error and the remaining steps still run. A dirty worktree stays, and with it its
// branch, for the next reaper pass.
func (c *Cleaner) Cleanup(ctx context.Context, p config.Project, task model.TaskID, pr int) error {
	branch, err := c.f.HeadBranch(ctx, p, pr)
	if err != nil {
		return fmt.Errorf("cleanup: read the head branch of #%d of project %s: %w", pr, p.Name, err)
	}
	if branch == "" {
		return fmt.Errorf("%w: #%d of project %s has no head branch; delete its branch by hand", ErrStepFailed, pr,
			p.Name)
	}
	var errs []error
	if err := c.f.DeleteBranch(ctx, p, branch); err != nil && !errors.Is(err, forge.ErrNotFound) {
		errs = append(errs, fmt.Errorf("cleanup: delete remote branch %s of project %s: %w", branch, p.Name, err))
	}
	if err := c.rel.ReleaseTask(ctx, p, task); err != nil {
		errs = append(errs, fmt.Errorf("%w: project %s: release the resources of task %s: %w", ErrStepFailed, p.Name,
			task, err))
	}
	if _, err := c.git(ctx, p, "remote", "prune", remote); err != nil {
		errs = append(errs, err)
	}
	if c.Mirror != nil {
		if err := c.Mirror.drop(ctx, p, branch); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// drop deletes the mirror's copy of branch; one it never had is nil.
func (m Mirror) drop(ctx context.Context, p config.Project, branch string) error {
	args := []string{"update-ref", "-d", m.Prefix + branch}
	if _, err := m.Runner.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram, "-C", m.Dir}, args...),
		Timeout: runtime.GitLimit(args...)}); err != nil {
		return fmt.Errorf("%w: project %s: delete %s%s in the mirror %s: %w", ErrStepFailed, p.Name, m.Prefix, branch, m.Dir, err)
	}
	return nil
}

// git runs git in p's checkout; a failure wraps ErrStepFailed and names the command.
func (c *Cleaner) git(ctx context.Context, p config.Project, args ...string) (runtime.Result, error) {
	argv := append([]string{gitProgram, "-C", p.Path}, args...)
	res, err := c.r.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.GitLimit(args...)})
	if err != nil {
		return res, fmt.Errorf("%w: project %s: git %s: %w", ErrStepFailed, p.Name, strings.Join(args, " "), err)
	}
	return res, nil
}
