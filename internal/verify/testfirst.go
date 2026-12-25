package verify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// StepTestFirst names the test-first check of a verify call: the branch's commit order before any commit is pushed
// (SCENARIOS VF-63).
const StepTestFirst = "test-first"

// headRef names the worktree's head for git.
const headRef = "HEAD"

// TestFirstFunc computes the test-first fact of head above origin/base in the worktree dir (review.TestFirst).
type TestFirstFunc func(ctx context.Context, runner runtime.Runner, dir, base, head string) (model.Fact, error)

// testFirstAdvice ends the log of a broken order.
const testFirstAdvice = "Reorder the commits before you push: the failing test is its own commit before the source change."

// testFirst runs the review's test-first computation on the worktree's commits above the base. A broken order fails
// only while no commit of the branch is pushed; a pushed branch is left to the review.
func (s *Service) testFirst(ctx context.Context, r runtime.Runner, p config.Project, tree string) (faninmcp.VerifyResult,
	error) {
	pass := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	if s.d.TestFirst == nil {
		return pass, nil
	}
	fact, err := s.d.TestFirst(ctx, r, tree, p.Base, headRef)
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: the test-first order: %w; fetch the base branch "+
			"and try again", p.Name, err)
	}
	if fact.Pass {
		return pass, nil
	}
	pushed, err := s.branchPushed(ctx, r, tree)
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: %w", p.Name, err)
	}
	if pushed {
		s.d.Log.WarnContext(ctx, "verify: the test-first order is broken on a pushed branch; the review decides",
			"project", p.Name, "reason", fact.Reason)
		return pass, nil
	}
	return faninmcp.VerifyResult{Outcome: faninmcp.OutcomeFail, Step: StepTestFirst, Detail: fact.Reason,
		Log: fact.Reason + "\n" + testFirstAdvice}, nil
}

// branchPushed reports whether origin has the worktree's branch; a detached head has none.
func (s *Service) branchPushed(ctx context.Context, r runtime.Runner, tree string) (bool, error) {
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", tree, gitRevParse, "--abbrev-ref", headRef},
		Timeout: headReadTimeout})
	if err != nil {
		return false, fmt.Errorf("read the branch of %s: %w", tree, err)
	}
	branch := strings.TrimSpace(string(res.Stdout))
	if branch == "" || branch == headRef || strings.HasPrefix(branch, "-") {
		return false, nil
	}
	_, err = r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", tree, gitRevParse, "--verify", "--quiet",
		remote + "/" + branch}, Timeout: headReadTimeout})
	var exit *runtime.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.Code == 1:
		return false, nil
	}
	return false, fmt.Errorf("read origin/%s: %w", branch, err)
}
