package sched

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
)

// OwnReposDir names the directory of the OwnRepos under fanind's state directory.
const OwnReposDir = "purity"

// The refs PureMerge fetches a project's base and the judged commit to, in the project's own repo.
const (
	ownBaseRef   = "refs/fanin/base"
	ownCommitRef = "refs/fanin/commit"
)

// errNoOwnRepo is a merge that cannot be judged because fanind has no repo of its own to do it in.
var errNoOwnRepo = errors.New("sched: no repo of fanind's own to check a merge in")

// OwnRepos are bare repos under Dir, one per project, that only fanind writes: no worker's git config, attributes,
// replace refs or objects reach them (SCENARIOS MG-43).
type OwnRepos struct {
	// Runner runs git on fanind's own host.
	Runner runtime.Runner
	Dir    string
	mu     sync.Mutex // one check at a time: they share the fetched refs
}

// ownEnv keeps the user's and the system's git config and attributes and all replace refs out of a git command.
func ownEnv() []string {
	return []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1"}
}

// PureMerge returns the first parent of commit when commit is exactly the clean merge of a commit on origin's base
// into that parent. It judges the commit as origin has it, in fanind's own repo and with git's built-in merge alone.
func (g GitBranchWork) PureMerge(ctx context.Context, p config.Project, commit string) (string, error) {
	if g.Own == nil || g.Own.Dir == "" {
		return "", fmt.Errorf("%w: project %s", errNoOwnRepo, p.Name)
	}
	g.Own.mu.Lock()
	defer g.Own.mu.Unlock()
	url, err := GitBranchWork{Runner: RunnerOn(g.Runner, p)}.git(ctx, p.Path, "remote", "get-url", "origin")
	if err != nil {
		return "", err
	}
	repo := filepath.Join(g.Own.Dir, p.Name+".git")
	git := func(ctx context.Context, args ...string) (string, error) {
		return g.Own.git(ctx, repo, ownEnv(), args...)
	}
	if _, err := git(ctx, "init", "--quiet", "--bare", "--template=", repo); err != nil {
		return "", err
	}
	// The fetch keeps the user's git config, which holds the credentials.
	if _, err := g.Own.git(ctx, repo, nil, "fetch", "--quiet", "--no-tags", strings.TrimSpace(url),
		"+refs/heads/"+p.Base+":"+ownBaseRef, "+"+commit+":"+ownCommitRef); err != nil {
		return "", err
	}
	parents, err := commitParents(ctx, git, commit)
	if err != nil {
		return "", err
	}
	if len(parents) != mergeParents {
		return "", fmt.Errorf("%w: %s is no merge of two parents", ErrNotPure, commit)
	}
	if err := pureMerge(ctx, git, commit, parents[0], parents[1], ownBaseRef); err != nil {
		return "", err
	}
	return parents[0], nil
}

// git runs one git command in repo with env.
func (o *OwnRepos) git(ctx context.Context, repo string, env []string, args ...string) (string, error) {
	argv := []string{gitBin, "--git-dir=" + repo, "-c", "core.attributesFile=" + os.DevNull}
	res, err := o.Runner.Run(ctx, runtime.Cmd{Argv: append(argv, args...), Env: env, Timeout: runtime.GitLimit(args...)})
	if err != nil {
		return "", fmt.Errorf("sched: git %s in %s: %w", args[0], repo, err)
	}
	return string(res.Stdout), nil
}
