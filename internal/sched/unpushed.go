package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
)

// ErrNoBranch is a run whose branch is not recorded, so its unpushed commits cannot be listed.
var ErrNoBranch = errors.New("sched: run branch not recorded")

// ErrNoScan is a scheduler without an Unpushed; it counts as unknown unpushed commits.
var ErrNoScan = errors.New("sched: no unpushed scan configured")

// Unpushed lists the commits of one branch that no remote has; *GitUnpushed is the real one.
type Unpushed interface {
	Unpushed(ctx context.Context, p config.Project, branch string) ([]string, error)
}

// GitUnpushed asks git in the project's checkout on its host, through the runner.
type GitUnpushed struct {
	Runner runtime.Runner
}

// Unpushed lists "<hash> <subject>" of every commit on branch that no remote-tracking ref holds (SCENARIOS
// AW-12): the scan covers only this branch.
func (g GitUnpushed) Unpushed(ctx context.Context, p config.Project, branch string) ([]string, error) {
	if branch == "" {
		return nil, ErrNoBranch
	}
	res, err := RunnerOn(g.Runner, p).Run(ctx, runtime.Cmd{Timeout: runtime.GitTimeout, Argv: []string{gitBin, "-C", p.Path, "log", "--format=%h %s",
		"refs/heads/" + branch, "--not", "--remotes", "--"}})
	if err != nil {
		return nil, fmt.Errorf("sched: list the unpushed commits of %s in %s: %w", branch, p.Path, err)
	}
	var out []string
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out, nil
}

// TreeAhead is what a worktree holds past a pushed head: whether it has no uncommitted files and how many commits
// of its HEAD the head lacks.
type TreeAhead struct {
	Clean   bool
	Commits int
}

// AheadReaders read a worktree against a pushed head; an optional part of a BranchWork (SCENARIOS GH-117).
type AheadReaders interface {
	Ahead(ctx context.Context, tree, head string) (TreeAhead, error)
}

// Ahead reads whether tree has uncommitted files and counts the commits of its HEAD that head lacks.
func (g GitBranchWork) Ahead(ctx context.Context, tree, head string) (TreeAhead, error) {
	status, err := g.git(ctx, tree, "status", "--porcelain")
	if err != nil {
		return TreeAhead{}, err
	}
	out, err := g.git(ctx, tree, "rev-list", "--count", head+"..HEAD", "--")
	if err != nil {
		return TreeAhead{}, err
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(out))
	if convErr != nil {
		return TreeAhead{}, fmt.Errorf("sched: git rev-list --count in %s answered %q, want a number", tree, out)
	}
	return TreeAhead{Clean: strings.TrimSpace(status) == "", Commits: n}, nil
}
