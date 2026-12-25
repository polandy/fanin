package guard

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// remote is the git remote of a worker's clone.
const remote = "origin"

// Stop returns why the run may not stop yet, empty when it may: a run with an open PR needs a clean worktree,
// nothing unpushed and a branch that is not behind its base where the PR overlaps it (stop_requires_base). A git answer it cannot read counts as unmet.
func (s *Service) Stop(ctx context.Context, id model.RunID, token string) (string, error) {
	run, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return "", err
	}
	pr := task.PR
	if run.Result != nil && run.Result.Kind == model.ResultDonePR && run.Result.PR > 0 {
		pr = run.Result.PR
	}
	if pr == 0 {
		return "", nil
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	if !ok {
		return "", nil
	}
	p = s.d.OnHost(p, task)
	tree, ok, err := s.d.Tree(ctx, p, task, run.Hint)
	if err != nil {
		return "", fmt.Errorf("guard: resolve the worktree of task %s: %w", task.ID, err)
	}
	if !ok {
		return "", nil
	}
	unmet := s.unmet(ctx, p, tree, pr)
	if len(unmet) == 0 {
		return "", nil
	}
	s.d.Log.WarnContext(ctx, "guard: stop refused", "task_id", string(task.ID), "run_id", string(id),
		"project", p.Name, "pr", pr, "unmet", len(unmet))
	return fmt.Sprintf("fanin: PR #%d is open, you cannot stop yet:\n- %s\nFix this, %s, then end with your status line again.",
		pr, strings.Join(unmet, "\n- "), pushWith(p)), nil
}

// unmet lists the stop conditions the worktree does not meet.
func (s *Service) unmet(ctx context.Context, p config.Project, tree string, pr int) []string {
	var out []string
	switch dirty, err := s.git(ctx, tree, "status", "--porcelain"); {
	case err != nil:
		out = append(out, unreadable(err))
	case strings.TrimSpace(dirty) != "":
		out = append(out, "the worktree has uncommitted changes; commit them or delete them")
	}
	if why := s.unpushed(ctx, p, tree); why != "" {
		out = append(out, why)
	}
	if _, err := s.git(ctx, tree, "fetch", remote, p.Base); err != nil {
		out = append(out, unreadable(err))
	} else if n, err := s.count(ctx, tree, "HEAD.."+remote+"/"+p.Base); err != nil {
		out = append(out, unreadable(err))
	} else if n > 0 {
		out = append(out, s.behind(ctx, p, tree, pr, n)...)
	}
	return out
}

// unpushed names the commits origin lacks, empty when there are none. A remote clone has no upstream: its
// origin/<branch> is the one fanind feeds back after each fanin_push (RH-40).
func (s *Service) unpushed(ctx context.Context, p config.Project, tree string) string {
	if !isRemote(p) {
		switch n, err := s.count(ctx, tree, "@{u}..HEAD"); {
		case err != nil:
			return "the branch has no readable upstream (" + err.Error() + "); push it with git push -u"
		case n > 0:
			return strconv.Itoa(n) + " commit(s) are not pushed; push them"
		}
		return ""
	}
	branch, err := s.git(ctx, tree, "branch", "--show-current")
	if err != nil {
		return unreadable(err)
	}
	if branch = strings.TrimSpace(branch); branch == "" {
		return "the worktree is on no branch; check out your branch, then " + pushWith(p)
	}
	switch n, err := s.count(ctx, tree, remote+"/"+branch+"..HEAD"); {
	case err != nil:
		return "cannot tell what of " + branch + " is pushed (" + err.Error() + "); " + pushWith(p)
	case n > 0:
		return strconv.Itoa(n) + " commit(s) are not pushed; " + pushWith(p)
	}
	return ""
}

func isRemote(p config.Project) bool { return p.Host != "" && p.Host != config.HostLocal }

// pushWith is how a worker of p pushes; git push is denied on a remote host.
func pushWith(p config.Project) string {
	if isRemote(p) {
		return "call " + faninmcp.ToolPush
	}
	return "push"
}

// behind names why a branch n commits behind its base blocks the stop: always under stop_requires_base always,
// otherwise only when the PR conflicts or touches a file the base changed. An unreadable answer blocks too.
func (s *Service) behind(ctx context.Context, p config.Project, tree string, pr, n int) []string {
	merge := fmt.Sprintf("the branch is %d commit(s) behind %s; git merge %s/%s, run the checks and %s",
		n, p.Base, remote, p.Base, pushWith(p))
	if p.StopRequiresBase == config.StopRequiresBaseAlways || s.d.PRs == nil {
		return []string{merge}
	}
	overlap, err := s.overlaps(ctx, p, tree, pr)
	switch {
	case err != nil:
		return []string{merge + " (cannot tell whether the PR overlaps it: " + err.Error() + ")"}
	case overlap != "":
		return []string{merge + " (" + overlap + ")"}
	}
	return nil
}

// overlaps says why the PR needs the base merged, empty when it conflicts with nothing the base changed.
func (s *Service) overlaps(ctx context.Context, p config.Project, tree string, pr int) (string, error) {
	view, err := s.d.PRs.PRView(ctx, p, pr)
	if err != nil {
		return "", fmt.Errorf("read PR #%d: %w", pr, err)
	}
	if view.Mergeable == forge.MergeableConflicted {
		return "the forge reports the PR as conflicting", nil
	}
	files, err := s.d.PRs.PRFiles(ctx, p, pr)
	if err != nil {
		return "", fmt.Errorf("read the files of PR #%d: %w", pr, err)
	}
	base := remote + "/" + p.Base
	mb, err := s.git(ctx, tree, "merge-base", "HEAD", base)
	if err != nil {
		return "", err
	}
	changed, err := s.git(ctx, tree, "diff", "--name-only", "--no-renames", strings.TrimSpace(mb)+".."+base)
	if err != nil {
		return "", err
	}
	mine := make(map[string]bool, len(files))
	for _, f := range files {
		mine[f] = true
	}
	for _, f := range strings.Split(changed, "\n") {
		if f = strings.TrimSpace(f); mine[f] {
			return "the base changed " + f + ", which the PR changes too", nil
		}
	}
	return "", nil
}

// count is the number of commits in a git rev range.
func (s *Service) count(ctx context.Context, tree, rng string) (int, error) {
	out, err := s.git(ctx, tree, "rev-list", "--count", rng)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("git rev-list --count %s printed %q: %w", rng, out, err)
	}
	return n, nil
}

func unreadable(err error) string { return "cannot read the git state (" + err.Error() + "); fix it" }
