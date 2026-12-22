package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
)

// ErrStackPush is a stacked branch whose copy on origin holds commits the worktree does not have.
var ErrStackPush = errors.New("sched: origin holds commits the stacked worktree lacks")

const (
	// replaySuffix names the throwaway worktree of a replay beside the task's own.
	replaySuffix = "-replay"
	// gitNo is git's exit code for a question answered no and for a cherry-pick that conflicts.
	gitNo = 1
)

// StackDiff is a move of the predecessor's head against what the stacked worktree changed (SCENARIOS CH-80, CH-81).
type StackDiff struct {
	// Contained is true when the worktree's HEAD already holds the new head.
	Contained bool
	// Moved are the files the move changed, Touched the ones the worktree changed, committed or not.
	Moved, Touched []string
}

// ReplayRequest is a stacked branch to bring onto the base after its predecessor's merge (SCENARIOS CH-85).
type ReplayRequest struct {
	// Tree has Branch checked out; no worker works in it.
	Tree, Branch string
	// Synced is the recorded predecessor head, Head the newest one known.
	Synced, Head string
}

// ReplayResult is a replay's outcome: Head is the pushed head; Conflicts or Dirty say why nothing was pushed.
type ReplayResult struct {
	Head      string
	Conflicts []string
	// Dirty lists tracked files with uncommitted changes.
	Dirty []string
}

// StackWork reads and replays stacked branches; an optional part of a BranchWork (SCENARIOS CH-78 to CH-86).
type StackWork interface {
	// StackFiles lists the files head changes against the project's base.
	StackFiles(ctx context.Context, p config.Project, tree, head string) ([]string, error)
	// StackDiff compares the predecessor's move on branch from one head to another with tree's own changes.
	StackDiff(ctx context.Context, tree, branch, from, to string) (StackDiff, error)
	// Replay brings the commits after the synced head onto the base and pushes them with a lease.
	Replay(ctx context.Context, p config.Project, req ReplayRequest) (ReplayResult, error)
}

// lines are the non-empty lines of out.
func lines(out string) []string {
	var l []string
	for _, s := range strings.Split(out, "\n") {
		if s = strings.TrimSpace(s); s != "" {
			l = append(l, s)
		}
	}
	return l
}

// yes runs a git command that answers by its exit code; any code but 0 and gitNo is an error.
func (g GitBranchWork) yes(ctx context.Context, tree string, args ...string) (bool, error) {
	_, err := g.git(ctx, tree, args...)
	var exit *runtime.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.Code == gitNo:
		return false, nil
	}
	return false, err
}

func (g GitBranchWork) line(ctx context.Context, tree string, args ...string) (string, error) {
	out, err := g.git(ctx, tree, args...)
	return strings.TrimSpace(out), err
}

// StackFiles lists the files head changes against origin's base.
func (g GitBranchWork) StackFiles(ctx context.Context, p config.Project, tree, head string) ([]string, error) {
	out, err := g.git(ctx, tree, "diff", "--name-only", "--no-renames", "origin/"+p.Base+"..."+head, "--")
	return lines(out), err
}

// StackDiff fetches branch in tree and reads both sides of the comparison.
func (g GitBranchWork) StackDiff(ctx context.Context, tree, branch, from, to string) (StackDiff, error) {
	var d StackDiff
	if _, err := g.git(ctx, tree, "fetch", "--quiet", "origin", branch); err != nil {
		return d, err
	}
	var err error
	if d.Contained, err = g.yes(ctx, tree, "merge-base", "--is-ancestor", to, "HEAD"); err != nil || d.Contained {
		return d, err
	}
	out, err := g.git(ctx, tree, "diff", "--name-only", "--no-renames", from, to, "--")
	if err != nil {
		return d, err
	}
	d.Moved = lines(out)
	for _, args := range [][]string{{"diff", "--name-only", "--no-renames", from, "--"},
		{"ls-files", "--others", "--exclude-standard"}} {
		if out, err = g.git(ctx, tree, args...); err != nil {
			return d, err
		}
		d.Touched = append(d.Touched, lines(out)...)
	}
	slices.Sort(d.Touched)
	d.Touched = slices.Compact(d.Touched)
	return d, nil
}

// Replay brings the branch in req.Tree onto origin's base in a throwaway worktree, moves the task's worktree there and
// pushes. A HEAD that already holds the base is only pushed, which also finishes a replay that was cut off.
func (g GitBranchWork) Replay(ctx context.Context, p config.Project, req ReplayRequest) (ReplayResult, error) {
	var res ReplayResult
	out, err := g.git(ctx, req.Tree, "diff", "--name-only", "HEAD", "--")
	if err != nil {
		return res, err
	}
	if res.Dirty = lines(out); len(res.Dirty) > 0 {
		return res, nil
	}
	if _, err := g.git(ctx, req.Tree, "fetch", "--quiet", "origin", p.Base); err != nil {
		return res, err
	}
	base := "origin/" + p.Base
	done, err := g.yes(ctx, req.Tree, "merge-base", "--is-ancestor", base, "HEAD")
	if err != nil {
		return res, err
	}
	if !done {
		head, conflicts, err := g.replayAside(ctx, req, base)
		if err != nil || len(conflicts) > 0 {
			res.Conflicts = conflicts
			return res, err
		}
		if _, err := g.git(ctx, req.Tree, "reset", "--quiet", "--keep", head); err != nil {
			return res, err
		}
	}
	res.Head, err = g.pushLeased(ctx, req.Tree, req.Branch)
	return res, err
}

// replayAside replays req onto base in a throwaway worktree and returns the new head or the conflicting files.
func (g GitBranchWork) replayAside(ctx context.Context, req ReplayRequest, base string) (head string,
	conflicts []string, err error) {
	from, err := g.replayFrom(ctx, req, base)
	if err != nil {
		return "", nil, err
	}
	own, err := g.git(ctx, req.Tree, "rev-list", "--reverse", "--no-merges", "HEAD", "^"+from, "^"+base)
	if err != nil {
		return "", nil, err
	}
	commits := lines(own)
	if len(commits) == 0 {
		head, err = g.line(ctx, req.Tree, "rev-parse", base)
		return head, nil, err
	}
	subject, err := g.line(ctx, req.Tree, "log", "-1", "--format=%s", commits[0])
	if err != nil {
		return "", nil, err
	}
	// One commit with everything the branch changed since from: its replay decides whether there is a conflict.
	net, err := g.line(ctx, req.Tree, "commit-tree", "HEAD^{tree}", "-p", from, "-m", subject)
	if err != nil {
		return "", nil, err
	}
	aside := req.Tree + replaySuffix
	if err := g.dropAside(ctx, req.Tree, aside); err != nil {
		return "", nil, err
	}
	if _, err := g.git(ctx, req.Tree, "worktree", "add", "--quiet", "--detach", aside, base); err != nil {
		return "", nil, err
	}
	defer func() { err = errors.Join(err, g.dropAside(context.WithoutCancel(ctx), req.Tree, aside)) }()
	if conflicts, err = g.pickAside(ctx, aside, net); err != nil || len(conflicts) > 0 {
		return "", conflicts, err
	}
	if head, err = g.line(ctx, aside, "rev-parse", "HEAD"); err != nil {
		return "", nil, err
	}
	kept, err := g.keepCommits(ctx, aside, base, head, commits)
	return kept, nil, err
}

// keepCommits replays commits one by one and returns that head when it holds the same files as net, else net.
func (g GitBranchWork) keepCommits(ctx context.Context, aside, base, net string, commits []string) (string, error) {
	if _, err := g.git(ctx, aside, "reset", "--quiet", "--hard", base); err != nil {
		return "", err
	}
	conflicts, err := g.pickAside(ctx, aside, commits...)
	if err != nil || len(conflicts) > 0 {
		return net, err
	}
	same, err := g.yes(ctx, aside, "diff", "--quiet", net, "HEAD", "--")
	if err != nil || !same {
		return net, err
	}
	return g.line(ctx, aside, "rev-parse", "HEAD")
}

// pickAside cherry-picks commits in aside without hooks; it returns the files of a conflict.
func (g GitBranchWork) pickAside(ctx context.Context, aside string, commits ...string) ([]string, error) {
	_, err := g.git(ctx, aside, append([]string{"-c", "core.hooksPath=/dev/null", "cherry-pick", "--allow-empty",
		"--keep-redundant-commits"}, commits...)...)
	if err == nil {
		return nil, nil
	}
	var exit *runtime.ExitError
	if !errors.As(err, &exit) || exit.Code != gitNo {
		return nil, err
	}
	out, readErr := g.git(ctx, aside, "diff", "--name-only", "--diff-filter=U", "--")
	if files := lines(out); readErr == nil && len(files) > 0 {
		return files, nil
	}
	return nil, errors.Join(err, readErr)
}

// replayFrom is the commit whose changes the base already holds: the newest predecessor commit in HEAD, or the fork
// from the base for a HEAD that no longer holds the synced head.
func (g GitBranchWork) replayFrom(ctx context.Context, req ReplayRequest, base string) (string, error) {
	held, err := g.yes(ctx, req.Tree, "merge-base", "--is-ancestor", req.Synced, "HEAD")
	if err != nil {
		return "", err
	}
	if !held {
		return g.line(ctx, req.Tree, "merge-base", "HEAD", base)
	}
	known, err := g.yes(ctx, req.Tree, "rev-parse", "--verify", "--quiet", req.Head+"^{commit}")
	if err != nil || !known {
		return req.Synced, err
	}
	return g.line(ctx, req.Tree, "merge-base", "HEAD", req.Head)
}

// dropAside removes the throwaway worktree at aside, if there is one.
func (g GitBranchWork) dropAside(ctx context.Context, tree, aside string) error {
	out, err := g.git(ctx, tree, "worktree", "list", "--porcelain")
	if err != nil || !slices.Contains(lines(out), "worktree "+aside) {
		return err
	}
	_, err = g.git(ctx, tree, "worktree", "remove", "--force", aside)
	return err
}

// pushLeased pushes tree's HEAD to branch with a lease on the head origin shows now. That head must be known to the
// worktree, now or before its last move, else ErrStackPush.
func (g GitBranchWork) pushLeased(ctx context.Context, tree, branch string) (string, error) {
	head, err := g.line(ctx, tree, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	ref := "refs/heads/" + branch
	out, err := g.git(ctx, tree, "ls-remote", "origin", ref)
	if err != nil {
		return "", err
	}
	var there string
	if f := strings.Fields(out); len(f) > 0 {
		there = f[0]
	}
	if there == head {
		return head, nil
	}
	if there != "" {
		known, err := g.heldBefore(ctx, tree, there)
		if err != nil {
			return "", err
		}
		if !known {
			return "", fmt.Errorf("%w: %s is at %s; fetch it, merge it in %s and push", ErrStackPush, branch, there, tree)
		}
	}
	_, err = g.git(ctx, tree, "push", "--no-verify", "--force-with-lease="+ref+":"+there, "origin", "HEAD:"+ref)
	return head, err
}

// heldBefore reports whether commit is part of tree's HEAD or of the HEAD before its last reset.
func (g GitBranchWork) heldBefore(ctx context.Context, tree, commit string) (bool, error) {
	if known, err := g.yes(ctx, tree, "rev-parse", "--verify", "--quiet", commit+"^{commit}"); err != nil || !known {
		return false, err
	}
	for _, rev := range []string{"HEAD", "ORIG_HEAD"} {
		if ok, err := g.yes(ctx, tree, "rev-parse", "--verify", "--quiet", rev); err != nil || !ok {
			if err != nil {
				return false, err
			}
			continue
		}
		if ok, err := g.yes(ctx, tree, "merge-base", "--is-ancestor", commit, rev); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}
