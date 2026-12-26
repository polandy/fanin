package verify

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// gitVerify makes rev-parse fail on a ref that names no object.
const gitVerify = "--verify"

// Head reads the commit the run's worktree is on, where the worktree is; a run with no worktree is ErrNoWorktree
// (SCENARIOS RP-60).
func (s *Service) Head(ctx context.Context, id model.RunID, token string) (string, error) {
	run, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return "", err
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	if !ok {
		return "", notConfigured(task.Project)
	}
	p = s.d.OnHost(p, task)
	tree, ok, err := s.d.Tree(ctx, p, task, run.Hint)
	if err != nil {
		return "", fmt.Errorf("verify: resolve the worktree of task %s: %w", task.ID, err)
	}
	if !ok {
		return "", fmt.Errorf("%w: run %q of project %q", ErrNoWorktree, id, p.Name)
	}
	r, err := s.runner(p)
	if err != nil {
		return "", err
	}
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", tree, gitRevParse, gitVerify, HeadRef},
		Timeout: headReadTimeout})
	if err != nil {
		return "", fmt.Errorf("verify: read the head of %s: %w", tree, err)
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}
