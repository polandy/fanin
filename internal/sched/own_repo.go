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

// ownCommitRef is the ref PureMerge fetches the judged commit to, in the project's own repo.
const ownCommitRef = "refs/fanin/commit"

// errNoOwnRepo is a merge that cannot be judged: fanind has no repo of its own to do it in or no forge to ask.
var errNoOwnRepo = errors.New("sched: no repo of fanind's own or no forge to check a merge with")

// BaseCommits tells whether p's base branch on the forge holds commit; *cmd/fanind's forges is the real one.
type BaseCommits interface {
	OnBase(ctx context.Context, p config.Project, commit string) (bool, error)
}

// OwnRepos are bare repos under Dir, one per project, that only fanind writes: no worker's git config, attributes,
// replace refs or objects reach them (SCENARIOS MG-43).
type OwnRepos struct {
	// Runner runs git on fanind's own host.
	Runner runtime.Runner
	Dir    string
	// Base is asked for the base branch, since a worker can point origin at a repo of its own.
	Base BaseCommits
	mu   sync.Mutex // one check at a time: they share the fetched ref
}

// ownEnv keeps the user's and the system's git config and attributes and all replace refs out of a git command.
func ownEnv() []string {
	return []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1"}
}

// PureMerge returns the first parent of commit when commit is exactly the clean merge of a commit on the forge's
// base into that parent. It judges the commit in fanind's own repo with git's built-in merge alone; origin only
// delivers the objects, which their ids prove.
func (g GitBranchWork) PureMerge(ctx context.Context, p config.Project, commit string) (string, error) {
	if g.Own == nil || g.Own.Dir == "" || g.Own.Base == nil {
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
	if _, err := g.Own.git(ctx, repo, nil, "fetch", "--quiet", "--no-tags", "--", strings.TrimSpace(url),
		"+"+commit+":"+ownCommitRef); err != nil {
		return "", err
	}
	parents, err := commitParents(ctx, git, commit)
	if err != nil {
		return "", err
	}
	if len(parents) != mergeParents {
		return "", fmt.Errorf("%w: %s is no merge of two parents", ErrNotPure, commit)
	}
	onBase, err := g.Own.Base.OnBase(ctx, p, parents[1])
	if err != nil {
		return "", fmt.Errorf("sched: ask the forge for %s on %s of %s: %w", parents[1], p.Base, p.Name, err)
	}
	if !onBase {
		return "", fmt.Errorf("%w: second parent %s of %s is not on %s", ErrNotPure, parents[1], commit, p.Base)
	}
	if err := pureMerge(ctx, git, commit, parents[0], parents[1]); err != nil {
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
