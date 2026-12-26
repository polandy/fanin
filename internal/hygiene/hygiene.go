// Package hygiene checks and repairs in Go what a PR needs before any review or nudge and takes no judgement: a
// conventional title and a branch that is not behind its base (SCENARIOS PH-1 to PH-4). No LLM is called.
package hygiene

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/worktree"
)

// The git program, the remote it works against and the porcelain keys of `git worktree list`.
const (
	gitProgram   = "git"
	remote       = "origin"
	headsRef     = "refs/heads/"
	keyWorktree  = "worktree "
	keyBranch    = "branch "
	mergeHeadRef = "MERGE_HEAD"
)

var (
	// ErrGit is a git command that failed or could not run.
	ErrGit = errors.New("hygiene: git failed")
	// ErrPush is a push of the merged base that the remote refused twice.
	ErrPush = errors.New("hygiene: push failed")
	// ErrTitle is a title the forge refused to change.
	ErrTitle = errors.New("hygiene: set title failed")
)

// ConventionalTitle reports whether title is "<type>[(scope)][!]: <subject>" with a Conventional Commit type.
func ConventionalTitle(title string) bool { return forge.ConventionalTitle(title) }

// Rewrite is the conventional title for a PR: the task title when it already is one, else "<type>: <task title>"
// with the type of the head branch (<type>/<slug>) or worktree.TypeDefault. The branch is the fallback subject.
func Rewrite(taskTitle, branch string) string {
	subject := strings.Join(strings.Fields(taskTitle), " ")
	if ConventionalTitle(subject) {
		return subject
	}
	typ := worktree.TypeDefault
	if t, _, ok := strings.Cut(branch, "/"); ok && slices.Contains(worktree.Types, t) {
		typ = t
	}
	if subject == "" {
		_, subject, _ = strings.Cut(branch, "/")
		subject = strings.ReplaceAll(subject, "-", " ")
	}
	return typ + ": " + subject
}

// Titles changes the title of a PR on its forge.
type Titles interface {
	SetTitle(ctx context.Context, repo string, number int, title string) error
}

// Request is one PR to tidy: head is the PR as the scheduler read it.
type Request struct {
	Project config.Project
	Repo    string
	// TaskID is the task that owns the PR now; its worktree is preferred over the branch's checkout.
	TaskID    string
	Head      forge.PR
	TaskTitle string
}

// Report says what Tidy changed on the PR.
type Report struct {
	// Title is the new title, empty when the title already matched.
	Title string
	// Merged is set when a branch behind the base was brought up to date with a push.
	Merged bool
	// Commit is the pushed base merge when Tidy itself made it; "" for one the worker had made but not pushed.
	Commit string
	// Conflict is set when the base does not merge cleanly: the merge is aborted and the worker is nudged.
	Conflict bool
	// Violations are the broken pr_title_pattern and commit_trailers rules (PH-10) and leftover files (SC-63), each with its
	// correction.
	Violations []string
}

// Changed reports whether the PR head moved or its title changed, so the PR must be read again.
func (r Report) Changed() bool { return r.Title != "" || r.Merged }

// Tidy repairs PR hygiene through a forge and a runner.
type Tidy struct {
	Titles Titles
	// Commits reads the PR's commits for commit_trailers; nil is an error when a project sets them.
	Commits Commits
	// Files reads the PR's files for the leftover check; nil is an error when a project has scope_mode advise.
	Files  Files
	Runner runtime.Runner
	// NumberCheck turns on the body-number and duplicate-number checks (SCENARIOS PH-18, PH-19).
	NumberCheck bool
}

// Run fixes the title and merges the base into the branch when it is behind. A conflicting merge is aborted and
// reported as Conflict; a push refused twice is ErrPush.
func (t Tidy) Run(ctx context.Context, req Request) (Report, error) {
	var rep Report
	if !ConventionalTitle(req.Head.Title) {
		title := Rewrite(req.TaskTitle, req.Head.HeadBranch)
		if err := t.Titles.SetTitle(ctx, req.Repo, req.Head.Number, title); err != nil {
			return rep, fmt.Errorf("%w: %s#%d title %q to %q: %w; set a Conventional Commit title by hand", ErrTitle,
				req.Repo, req.Head.Number, req.Head.Title, title, err)
		}
		rep.Title = title
	}
	up, err := t.catchUp(ctx, req)
	rep.Merged, rep.Commit, rep.Conflict = up.pushed, up.commit, up.conflict
	if err != nil {
		return rep, err
	}
	title := req.Head.Title
	if rep.Title != "" {
		title = rep.Title
	}
	rep.Violations, err = t.violations(ctx, req, title)
	if err != nil || !t.NumberCheck {
		return rep, err
	}
	dir, err := t.worktreeOf(ctx, req.Project, req.Head.HeadBranch, req.TaskID)
	if err != nil || dir == "" {
		return rep, err
	}
	nums, err := t.numberViolations(ctx, req, dir)
	rep.Violations = append(rep.Violations, nums...)
	return rep, err
}

// pushAttempts is how many times a refused push is tried: once, and once more after a fresh fetch.
const pushAttempts = 2

// caughtUp is what a catch-up did: commit is the pushed base merge, "" when this catch-up did not make it.
type caughtUp struct {
	commit           string
	pushed, conflict bool
}

// catchUp merges origin/<base> into the worktree of the task that owns the PR when the remote head lacks it and
// pushes the merge. The local branch first takes the remote head in by merge. A branch without a worktree (an
// opencode sandbox) is left alone.
func (t Tidy) catchUp(ctx context.Context, req Request) (caughtUp, error) {
	for attempt := 1; ; attempt++ {
		up, err := t.attempt(ctx, req)
		if !errors.Is(err, ErrPush) || attempt >= pushAttempts {
			return up, err
		}
	}
}

func (t Tidy) attempt(ctx context.Context, req Request) (caughtUp, error) {
	p, branch := req.Project, req.Head.HeadBranch
	dir, err := t.worktreeOf(ctx, p, branch, req.TaskID)
	if err != nil || dir == "" {
		return caughtUp{}, err
	}
	if _, err := t.git(ctx, dir, "fetch", remote, p.Base, branch); err != nil {
		return caughtUp{}, err
	}
	base, head := remote+"/"+p.Base, remote+"/"+branch
	out, err := t.git(ctx, dir, "rev-list", "--count", head+".."+base)
	if err != nil {
		return caughtUp{}, err
	}
	if n, convErr := strconv.Atoi(strings.TrimSpace(out)); convErr != nil {
		return caughtUp{}, fmt.Errorf("%w: git rev-list --count in %s answered %q, want a number", ErrGit, dir, out)
	} else if n == 0 {
		return caughtUp{}, nil
	}
	orig, err := t.git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return caughtUp{}, err
	}
	before, conflict, err := t.mergeBoth(ctx, dir, head, base)
	if err != nil || conflict {
		return caughtUp{conflict: conflict}, err
	}
	if err := mergecheck.Check(ctx, t.Runner, dir, mergecheck.All); err != nil {
		if _, resetErr := t.git(ctx, dir, "reset", "--hard", strings.TrimSpace(orig)); resetErr != nil {
			err = errors.Join(err, resetErr)
		}
		return caughtUp{}, fmt.Errorf("%s of %s not pushed: %w", branch, p.Name, err)
	}
	merge, err := t.git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return caughtUp{}, err
	}
	if _, err := t.git(ctx, dir, "push", remote, "HEAD:"+headsRef+branch); err != nil {
		return caughtUp{}, fmt.Errorf("%w: %s of %s: %w; push it by hand or merge %s again", ErrPush, branch, p.Name,
			err, base)
	}
	up := caughtUp{pushed: true}
	if merge != before {
		up.commit = strings.TrimSpace(merge)
	}
	return up, nil
}

// mergeBoth merges the remote head and then the base into HEAD of dir; before is HEAD between the two.
func (t Tidy) mergeBoth(ctx context.Context, dir, head, base string) (before string, conflict bool, err error) {
	if _, err := t.git(ctx, dir, "merge", "--no-edit", head); err != nil {
		return "", true, t.abort(ctx, dir, err)
	}
	if before, err = t.git(ctx, dir, "rev-parse", "HEAD"); err != nil {
		return "", false, err
	}
	if _, err := t.git(ctx, dir, "merge", "--no-edit", base); err != nil {
		return "", true, t.abort(ctx, dir, err)
	}
	return before, false, nil
}

// abort leaves a failed merge: a conflict is aborted and is no error; any other merge failure is.
func (t Tidy) abort(ctx context.Context, dir string, mergeErr error) error {
	if _, err := t.git(ctx, dir, "rev-parse", "-q", "--verify", mergeHeadRef); err != nil {
		return fmt.Errorf("%w: merge in %s: %w", ErrGit, dir, mergeErr)
	}
	if _, err := t.git(ctx, dir, "merge", "--abort"); err != nil {
		return fmt.Errorf("%w: abort the conflicting merge in %s: %w; run git merge --abort there", ErrGit, dir, err)
	}
	return nil
}

// worktreeOf is the path of the worktree that has branch checked out, or "" when none has; when the task's own
// worktree is among the candidates it wins. A worktree on another branch is never used.
func (t Tidy) worktreeOf(ctx context.Context, p config.Project, branch, task string) (string, error) {
	out, err := t.git(ctx, p.Path, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	owner, found := worktree.Prefix(p, task), ""
	var dir string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, keyWorktree):
			dir = filepath.Clean(strings.TrimPrefix(line, keyWorktree))
		case line == keyBranch+headsRef+branch:
			if task != "" && worktree.Owns(owner, dir) {
				return dir, nil
			}
			if found == "" {
				found = dir
			}
		}
	}
	return found, nil
}

func (t Tidy) git(ctx context.Context, dir string, args ...string) (string, error) {
	res, err := t.Runner.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram, "-C", dir}, args...),
		Timeout: runtime.GitLimit(args...)})
	if err != nil {
		return "", fmt.Errorf("%w: git %s in %s: %w", ErrGit, strings.Join(args, " "), dir, err)
	}
	return string(res.Stdout), nil
}
