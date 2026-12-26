package verify

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// OwnerHint tells the worker of a run which files of its branch the gate will hold for the owner in every project, ""
// for none. It judges the committed diff with the gate's own rule and refuses nothing: a diff it cannot read is said,
// and the gate decides (SCENARIOS GD-16).
func (s *Service) OwnerHint(ctx context.Context, id model.RunID, token string) string {
	files, err := s.ownerFiles(ctx, id, token)
	if err != nil {
		s.d.Log.WarnContext(ctx, "verify: cannot tell which files need the owner's go", "run_id", string(id), "err", err)
		return fmt.Sprintf("fanin: cannot tell whether this push needs the owner's go (%v); the gate checks the PR", err)
	}
	if len(files) == 0 {
		return ""
	}
	return "fanin: the PR of this branch waits for the owner's go because of: " + strings.Join(files, ", ") +
		". Every change of a workflow, secret or owner-path list file and every loosening of a build, lint, verify or " +
		"agent file needs it. Put these files into a PR of their own, so the rest merges without waiting."
}

// ownerFiles names the protected files of the run's branch that need the owner's go.
func (s *Service) ownerFiles(ctx context.Context, id model.RunID, token string) ([]string, error) {
	run, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return nil, err
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	if !ok {
		return nil, fmt.Errorf("verify: project %q is not configured; add projects/%s.yaml", task.Project, task.Project)
	}
	p = s.d.OnHost(p, task)
	tree, ok, err := s.d.Tree(ctx, p, task, run.Hint)
	if err != nil {
		return nil, fmt.Errorf("verify: resolve the worktree of task %s: %w", task.ID, err)
	}
	if !ok {
		return nil, fmt.Errorf("%w: run %q of project %q", ErrNoWorktree, id, p.Name)
	}
	r, err := s.runner(p)
	if err != nil {
		return nil, err
	}
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-c", "core.quotePath=false", gitDiff, "-M",
		"--src-prefix=a/", "--dst-prefix=b/", remote + "/" + p.Base + "...HEAD"}, Dir: tree, Timeout: scopeDiffTimeout})
	if err != nil {
		return nil, fmt.Errorf("verify: project %q: read the diff against %s/%s: %w", p.Name, remote, p.Base, err)
	}
	if strings.TrimSpace(string(res.Stdout)) == "" {
		return nil, nil
	}
	patches, err := forge.SplitDiff(string(res.Stdout))
	if err != nil {
		return nil, fmt.Errorf("verify: project %q: %w", p.Name, err)
	}
	return gate.ProtectedNeedingGo(patches, p.Gate.OwnerPathsFile), nil
}
