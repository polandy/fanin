package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/runtime"
)

// MaxHandoverCommits is how many of the branch's newest commits a handover lists.
const MaxHandoverCommits = 30

// gitBin is the git binary the scheduler runs in a worktree.
const gitBin = "git"

// ErrNoBranchWork is a scheduler without a BranchWork: a spent run's work is not saved and its commits are unread.
var ErrNoBranchWork = errors.New("sched: no branch work configured")

// ErrNoPRView is a scheduler without a PRViews: a handover cannot read the task's PR.
var ErrNoPRView = errors.New("sched: no PR view configured")

// BranchLog is a branch's commits past the base, newest first, and their diff stat.
type BranchLog struct {
	Commits []string
	Stat    string
}

// BranchWork saves a spent run's work and reads its branch for the handover; GitBranchWork is the real one
// (SCENARIOS AW-35, AW-36).
type BranchWork interface {
	// Save commits the uncommitted work in tree and pushes its unpushed commits to branch; it returns the new
	// commit, "" for a clean tree.
	Save(ctx context.Context, p config.Project, tree, branch, message string) (string, error)
	// PushUnpushed pushes the commits of tree's HEAD that no origin ref has to branch, never forced and without
	// committing anything; pushed says whether it did and head is then the new head. A push refused because origin
	// has another head is ErrPushRejected, with HEAD as head.
	PushUnpushed(ctx context.Context, tree, branch string) (head string, pushed bool, err error)
	// RemoteHead reads the head of branch from origin itself, not from a tracking ref.
	RemoteHead(ctx context.Context, tree, branch string) (string, error)
	// Log reads the commits of tree's HEAD past the project's base and their diff stat.
	Log(ctx context.Context, p config.Project, tree string) (BranchLog, error)
}

// PRViews reads one PR of a project with its checks; nil leaves the handover's PR section unread.
type PRViews interface {
	PRView(ctx context.Context, p config.Project, pr int) (forge.PR, error)
}

// PRDiffSizes reads how many lines a PR changes; an optional part of PRViews, so a merge without it records no diff size.
type PRDiffSizes interface {
	PRDiffLines(ctx context.Context, p config.Project, pr int) (int64, error)
}

// BaseContainers tells whether a branch already holds the base head; an optional part of a BranchWork.
type BaseContainers interface {
	ContainsBase(ctx context.Context, p config.Project, tree, branch string) (bool, error)
}

// BaseMerges tells whether a branch moved from one head to another only by merge commits; an optional part of a
// BranchWork.
type BaseMerges interface {
	OnlyMerges(ctx context.Context, tree, from, to string) (bool, error)
}

// PureMerges tells whether a commit is a merge of the base that adds nothing of its own; an optional part of a
// BranchWork, so a go without it never crosses a head move (SCENARIOS MG-43).
type PureMerges interface {
	// PureMerge returns the first parent of commit; ErrNotPure says what else commit holds.
	PureMerge(ctx context.Context, p config.Project, tree, commit string) (parent string, err error)
}

// TrackedFiles tells whether git tracks a path in a worktree; an optional part of a BranchWork.
type TrackedFiles interface {
	Tracked(ctx context.Context, tree, path string) (bool, error)
}

// GitBranchWork runs git in the run's worktree, through the runner.
type GitBranchWork struct {
	Runner runtime.Runner
}

func (g GitBranchWork) git(ctx context.Context, tree string, args ...string) (string, error) {
	res, err := g.Runner.Run(ctx, runtime.Cmd{Timeout: runtime.GitTimeout,
		Argv: append([]string{gitBin, "-C", tree}, args...)})
	if err != nil {
		return "", fmt.Errorf("sched: git %s in %s: %w", args[0], tree, err)
	}
	return string(res.Stdout), nil
}

// Save commits everything uncommitted in tree, hooks skipped, and pushes HEAD to branch without force; a clean
// tree pushes only when HEAD holds commits no origin ref has (SCENARIOS AW-51).
func (g GitBranchWork) Save(ctx context.Context, _ config.Project, tree, branch, message string) (string, error) {
	if branch == "" {
		return "", fmt.Errorf("%w: save the work in %s", ErrNoBranch, tree)
	}
	status, err := g.git(ctx, tree, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(status) == "" {
		_, _, err := g.PushUnpushed(ctx, tree, branch)
		return "", err
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "--no-verify", "-m", message}} {
		if _, err := g.git(ctx, tree, args...); err != nil {
			return "", err
		}
	}
	head, err := g.git(ctx, tree, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if _, err := g.git(ctx, tree, "push", "--no-verify", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return "", err
	}
	return strings.TrimSpace(head), nil
}

// rejectedMarkers are the stderr texts of a git push refused because origin has another head.
var rejectedMarkers = []string{"[rejected]", "non-fast-forward", "fetch first"}

// rejectedPush is a git push refused because origin has another head: ErrPushRejected with git's text alone.
type rejectedPush struct{ err error }

// Error is the text of the git error.
func (e rejectedPush) Error() string { return e.err.Error() }

// Unwrap gives ErrPushRejected and the git error.
func (e rejectedPush) Unwrap() []error { return []error{ErrPushRejected, e.err} }

// pushError wraps err as a rejectedPush when git refused the push over another head on origin.
func pushError(err error) error {
	var ee *runtime.ExitError
	if errors.As(err, &ee) &&
		slices.ContainsFunc(rejectedMarkers, func(m string) bool { return strings.Contains(ee.StderrTail, m) }) {
		return rejectedPush{err: err}
	}
	return err
}

// PushUnpushed pushes HEAD to branch without force when it holds commits that no origin ref has (SCENARIOS GH-100).
func (g GitBranchWork) PushUnpushed(ctx context.Context, tree, branch string) (string, bool, error) {
	if branch == "" {
		return "", false, fmt.Errorf("%w: push the commits in %s", ErrNoBranch, tree)
	}
	out, err := g.git(ctx, tree, "rev-list", "--count", "HEAD", "--not", "--remotes=origin")
	if err != nil {
		return "", false, err
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(out))
	if convErr != nil {
		return "", false, fmt.Errorf("sched: git rev-list --count in %s answered %q, want a number", tree, out)
	}
	if n == 0 {
		return "", false, nil
	}
	head, err := g.git(ctx, tree, "rev-parse", "HEAD")
	if err != nil {
		return "", false, err
	}
	head = strings.TrimSpace(head)
	if _, err := g.git(ctx, tree, "push", "--no-verify", "origin", head+":refs/heads/"+branch); err != nil {
		if err = pushError(err); errors.Is(err, ErrPushRejected) {
			return head, false, err
		}
		return "", false, err
	}
	return head, true, nil
}

// RemoteHead asks origin for the head of branch; a branch origin does not have is an error (SCENARIOS AW-65).
func (g GitBranchWork) RemoteHead(ctx context.Context, tree, branch string) (string, error) {
	ref := "refs/heads/" + branch
	out, err := g.git(ctx, tree, "ls-remote", "origin", ref)
	if err != nil {
		return "", err
	}
	sha, name, _ := strings.Cut(strings.TrimSpace(out), "\t")
	if sha == "" || name != ref {
		return "", fmt.Errorf("sched: git ls-remote origin %s in %s answered %q, want its head", ref, tree, out)
	}
	return sha, nil
}

// Log lists the newest MaxHandoverCommits commits of HEAD past origin's base and the diff stat against it.
func (g GitBranchWork) Log(ctx context.Context, p config.Project, tree string) (BranchLog, error) {
	base := "origin/" + p.Base
	out, err := g.git(ctx, tree, "log", "--max-count="+strconv.Itoa(MaxHandoverCommits), "--format=%h %s",
		base+"..HEAD", "--")
	if err != nil {
		return BranchLog{}, err
	}
	var l BranchLog
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			l.Commits = append(l.Commits, line)
		}
	}
	stat, err := g.git(ctx, tree, "diff", "--stat", base+"...HEAD", "--")
	if err != nil {
		return BranchLog{}, err
	}
	l.Stat = strings.TrimRight(stat, "\n")
	return l, nil
}

// Head names the branch tree has checked out; a detached HEAD or an unreadable worktree is an error (AW-60).
func (g GitBranchWork) Head(ctx context.Context, tree string) (string, error) {
	out, err := g.git(ctx, tree, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ContainsBase fetches the base and the branch in tree and reports whether origin's branch holds origin's base head.
func (g GitBranchWork) ContainsBase(ctx context.Context, p config.Project, tree, branch string) (bool, error) {
	if _, err := g.git(ctx, tree, "fetch", "origin", p.Base, branch); err != nil {
		return false, err
	}
	out, err := g.git(ctx, tree, "rev-list", "--count", "origin/"+branch+"..origin/"+p.Base)
	if err != nil {
		return false, err
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(out))
	if convErr != nil {
		return false, fmt.Errorf("sched: git rev-list --count in %s answered %q, want a number", tree, out)
	}
	return n == 0, nil
}

// OnlyMerges fetches origin in tree and reports whether to descends from from with merge commits alone on its
// first-parent line: the push only brought the base in.
func (g GitBranchWork) OnlyMerges(ctx context.Context, tree, from, to string) (bool, error) {
	if _, err := g.git(ctx, tree, "fetch", "origin"); err != nil {
		return false, err
	}
	behind, err := g.git(ctx, tree, "rev-list", "--count", to+".."+from)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(behind) != "0" {
		return false, nil
	}
	own, err := g.git(ctx, tree, "rev-list", "--first-parent", "--no-merges", "--count", from+".."+to)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(own) == "0", nil
}

// PureMerge fetches origin in tree and returns the first parent of commit when commit is exactly the clean merge of a
// commit on origin's base into that parent.
func (g GitBranchWork) PureMerge(ctx context.Context, p config.Project, tree, commit string) (string, error) {
	if _, err := g.git(ctx, tree, "fetch", "origin"); err != nil {
		return "", err
	}
	git := func(ctx context.Context, args ...string) (string, error) { return g.git(ctx, tree, args...) }
	parents, err := commitParents(ctx, git, commit)
	if err != nil {
		return "", err
	}
	if len(parents) != mergeParents {
		return "", fmt.Errorf("%w: %s is no merge of two parents", ErrNotPure, commit)
	}
	if err := pureMerge(ctx, git, commit, parents[0], parents[1], "origin/"+p.Base); err != nil {
		return "", err
	}
	return parents[0], nil
}

// Tracked reports whether git tracks path in tree; a path git excludes or does not know is not tracked.
func (g GitBranchWork) Tracked(ctx context.Context, tree, path string) (bool, error) {
	out, err := g.git(ctx, tree, "ls-files", "--", path)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// MergeInspector reports what the last merge commit of a branch dropped or left conflicted; an optional part of a
// BranchWork.
type MergeInspector interface {
	// MergeFacts is "" when the branch has no merge past the base or its last merge is clean, else the findings.
	MergeFacts(ctx context.Context, p config.Project, tree string) (string, error)
}

// MergeFacts runs the merge check on the newest merge commit of HEAD past origin's base, which names the branch
// file a merge dropped and the markers it kept.
func (g GitBranchWork) MergeFacts(ctx context.Context, p config.Project, tree string) (string, error) {
	out, err := g.git(ctx, tree, "rev-list", "--merges", "--max-count=1", "origin/"+p.Base+"..HEAD", "--")
	if err != nil {
		return "", err
	}
	rev := strings.TrimSpace(out)
	if rev == "" {
		return "", nil
	}
	err = mergecheck.CheckRev(ctx, g.Runner, tree, mergecheck.All, rev)
	if errors.Is(err, mergecheck.ErrBadMerge) {
		return fmt.Sprintf("merge commit %s: %s", rev[:min(shortSHA, len(rev))], strings.TrimPrefix(err.Error(),
			mergecheck.ErrBadMerge.Error()+": ")), nil
	}
	return "", err
}

// Salvager reads what a run changed and saves a cancelled run's work; an optional part of a BranchWork (SCENARIOS
// SC-27, SP-36).
type Salvager interface {
	// Changed lists the files of tree's commits past origin's base plus its uncommitted and untracked files.
	Changed(ctx context.Context, p config.Project, tree string) ([]string, error)
	// Salvage commits everything uncommitted in tree, hooks skipped, and pushes HEAD to branch when it holds commits
	// past origin's base; it reports whether it pushed.
	Salvage(ctx context.Context, p config.Project, tree, branch, message string) (bool, error)
}

// Changed lists the files tree changed against origin's base, committed or not, each once and sorted.
func (g GitBranchWork) Changed(ctx context.Context, p config.Project, tree string) ([]string, error) {
	var files []string
	for _, args := range [][]string{
		{"diff", "--name-only", "origin/" + p.Base + "...HEAD", "--"},
		{"diff", "--name-only", "HEAD", "--"},
		{"ls-files", "--others", "--exclude-standard"},
	} {
		out, err := g.git(ctx, tree, args...)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				files = append(files, line)
			}
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

// Salvage commits the uncommitted work in tree and pushes HEAD to branch without force when HEAD holds commits past
// origin's base.
func (g GitBranchWork) Salvage(ctx context.Context, p config.Project, tree, branch, message string) (bool, error) {
	status, err := g.git(ctx, tree, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(status) != "" {
		for _, args := range [][]string{{"add", "-A"}, {"commit", "--no-verify", "-m", message}} {
			if _, err := g.git(ctx, tree, args...); err != nil {
				return false, err
			}
		}
	}
	out, err := g.git(ctx, tree, "rev-list", "--count", "origin/"+p.Base+"..HEAD")
	if err != nil {
		return false, err
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(out))
	if convErr != nil {
		return false, fmt.Errorf("sched: git rev-list --count in %s answered %q, want a number", tree, out)
	}
	if n == 0 {
		return false, nil
	}
	if _, err := g.git(ctx, tree, "push", "--no-verify", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return false, err
	}
	return true, nil
}
