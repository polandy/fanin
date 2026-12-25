package verify

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// scope compares the branch's changed paths with the task's allowed_paths, read now, with the matcher the gate's
// fanin/scope uses. A task without allowed_paths is not checked; a diff that cannot be read is an error. Files
// outside a list that is only a hint pass and are named in the note, except the held ones (SCENARIOS SC-57, SC-65).
func (s *Service) scope(ctx context.Context, r runtime.Runner, p config.Project, task model.Task, tree string) (faninmcp.VerifyResult,
	error) {
	pass := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	if len(task.AllowedPaths) == 0 {
		return pass, nil
	}
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "diff", "--name-only", "--no-renames", "-z",
		remote + "/" + p.Base + "...HEAD"}, Dir: tree, Timeout: scopeDiffTimeout})
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: list the changed paths against %s/%s: %w; "+
			"fetch the base branch and try again", p.Name, remote, p.Base, err)
	}
	var files []string
	for f := range strings.SplitSeq(string(res.Stdout), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	out := scope.Outside(task.AllowedPaths, files)
	if len(out) == 0 {
		return pass, nil
	}
	patches, err := s.diffPatches(ctx, r, p, tree, slices.Concat(out, scope.RegistryFiles()))
	if err != nil {
		return faninmcp.VerifyResult{}, err
	}
	follow := scope.ImportFollowUps(task.AllowedPaths, out, patches)
	out = slices.DeleteFunc(out, func(o string) bool { return slices.Contains(follow, o) })
	facts := scope.Facts{Allowed: task.AllowedPaths, Text: task.Prompt, Shared: p.ScopeSharedPaths,
		Read: s.readFile(ctx, r, p, tree), List: s.listDir(ctx, r, p, tree)}
	if p.Quality != nil {
		facts.Guard = p.Quality.GuardPaths
	}
	if facts, patches, err = s.renumberFacts(ctx, r, p, task, tree, facts, out, patches); err != nil {
		return faninmcp.VerifyResult{}, err
	}
	out, _, err = scope.Resolve(facts, out, patches)
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: %w", p.Name, err)
	}
	if len(out) == 0 {
		return pass, nil
	}
	if p.ScopeAdvises(task) {
		held := scope.Held(p.ScopeSharedPaths, out)
		if len(held) == 0 {
			pass.Note = scope.Advice(out)
			return pass, nil
		}
		out = held
	}
	return faninmcp.VerifyResult{Outcome: faninmcp.OutcomeFail, Step: StepScope,
		Detail: fmt.Sprintf("changed paths outside allowed_paths: %d", len(out)),
		Log: "outside allowed_paths " + strings.Join(task.AllowedPaths, ", ") + ":\n" + strings.Join(out, "\n") +
			"\nRevert the change to each path (a rename or deletion counts by both paths), or report blocked with " +
			"reason needs_decision and widen_paths naming the paths; fanind then widens the scope or asks the owner."}, nil
}

// diffPatches reads the branch's diff of paths against the base (SCENARIOS SC-18, SC-21..SC-23).
func (s *Service) diffPatches(ctx context.Context, r runtime.Runner, p config.Project, tree string, paths []string) (
	[]forge.FilePatch, error) {
	argv := append([]string{gitProgram, "diff", "--no-renames", "-U0", remote + "/" + p.Base + "...HEAD", "--"}, paths...)
	res, err := r.Run(ctx, runtime.Cmd{Argv: argv, Dir: tree, Timeout: scopeDiffTimeout})
	if err != nil {
		return nil, fmt.Errorf("verify: project %q: read the diff of the paths outside allowed_paths: %w; "+
			"fetch the base branch and try again", p.Name, err)
	}
	if strings.TrimSpace(string(res.Stdout)) == "" {
		return nil, nil
	}
	patches, err := forge.SplitDiff(string(res.Stdout))
	if err != nil {
		return nil, fmt.Errorf("verify: project %q: %w", p.Name, err)
	}
	return patches, nil
}
