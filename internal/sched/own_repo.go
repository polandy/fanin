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
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

// OwnReposDir names the directory of the OwnRepos under fanind's state directory.
const OwnReposDir = "purity"

// ownCommitRef is the ref PureMerge fetches the judged commit to, in the project's own repo.
const ownCommitRef = "refs/fanin/commit"

// ownBaseRef is the ref PredictTree fetches the base head to.
const ownBaseRef = "refs/fanin/base"

// gitFetch is the git subcommand that brings a commit into an own repo.
const gitFetch = "fetch"

// errNoOwnRepo is a merge that cannot be judged: fanind has no repo of its own to do it in or no forge to ask.
var errNoOwnRepo = errors.New("sched: no repo of fanind's own or no forge to check a merge with")

// BaseCommits tells whether p's base branch on the forge holds commit; *cmd/fanind's forges is the real one.
type BaseCommits interface {
	OnBase(ctx context.Context, p config.Project, commit string) (bool, error)
}

// PushPRs reads the PRs a push to one of fanind's refs is made of; *cmd/fanind's forges is the real one.
type PushPRs interface {
	// PushPR reads PR pr of p; it is an error when remote is not p's repo, and forge.ErrNoPushedRefs when p's forge has no
	// CI on fanind's refs.
	PushPR(ctx context.Context, p config.Project, remote string, pr int) (forge.PR, error)
}

// PRHead is a PR and the head of it that was approved.
type PRHead struct {
	Number int
	Head   string
}

// RefPush is a commit fanind pushes to a ref of its own (SCENARIOS MG-51).
type RefPush struct {
	Ref    forge.OwnRef
	Commit string
	// Expect is the commit the ref holds now; empty when the ref must not exist yet.
	Expect string
	// Heads are all PRs whose changes Commit holds: one PR at Commit for forge.RefFull, every member for forge.RefTrain.
	Heads []PRHead
}

// OwnRepos are bare repos under Dir, one per project, that only fanind writes: no worker's git config, attributes,
// replace refs or objects reach them (SCENARIOS MG-43).
type OwnRepos struct {
	// Runner runs git on fanind's own host.
	Runner runtime.Runner
	Dir    string
	// Base is asked for the base branch, since a worker can point origin at a repo of its own.
	Base BaseCommits
	// PRs is asked for the PRs of a push; nil pushes nothing.
	PRs PushPRs
	mu  sync.Mutex // one check at a time: they share the fetched ref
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
	url, err := g.originURL(ctx, p)
	if err != nil {
		return "", err
	}
	repo, err := g.Own.open(ctx, p)
	if err != nil {
		return "", err
	}
	if err := g.Own.fetch(ctx, repo, url, "+"+commit+":"+ownCommitRef); err != nil {
		return "", err
	}
	git := g.Own.isolated(repo)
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

// PredictTree returns the tree a squash merge of head into base gives, both full commit ids on origin (SCENARIOS
// MG-52). ErrMergeConflicts is a merge that conflicts; any other error is no verdict.
func (g GitBranchWork) PredictTree(ctx context.Context, p config.Project, base, head string) (string, error) {
	if !forge.IsCommitID(base) || !forge.IsCommitID(head) {
		return "", fmt.Errorf("%w: tree of %q merged into %q; pass two full commit ids", forge.ErrInvalidRequest, head, base)
	}
	if g.Own == nil || g.Own.Dir == "" {
		return "", fmt.Errorf("%w: project %s", errNoOwnRepo, p.Name)
	}
	g.Own.mu.Lock()
	defer g.Own.mu.Unlock()
	url, err := g.originURL(ctx, p)
	if err != nil {
		return "", err
	}
	repo, err := g.Own.open(ctx, p)
	if err != nil {
		return "", err
	}
	if err := g.Own.fetch(ctx, repo, url, "+"+base+":"+ownBaseRef, "+"+head+":"+ownCommitRef); err != nil {
		return "", err
	}
	return mergeTree(ctx, g.Own.isolated(repo), base, head)
}

// PushRef pushes a commit to one of fanind's refs on p's origin (SCENARIOS MG-51). Another commit than req.Expect on
// the ref is ErrPushRejected; a PR of a fork, or of unknown origin, is forge.ErrForkHead. A train's commit must be in
// the own repo already.
func (g GitBranchWork) PushRef(ctx context.Context, p config.Project, req RefPush) error {
	if err := req.check(p.Base); err != nil {
		return err
	}
	if g.Own == nil || g.Own.Dir == "" || g.Own.PRs == nil {
		return fmt.Errorf("%w: project %s", errNoOwnRepo, p.Name)
	}
	g.Own.mu.Lock()
	defer g.Own.mu.Unlock()
	url, err := g.originURL(ctx, p)
	if err != nil {
		return err
	}
	for _, h := range req.Heads {
		pr, err := g.Own.PRs.PushPR(ctx, p, url, h.Number)
		if err != nil {
			return fmt.Errorf("sched: read PR %d of %s for %s: %w", h.Number, p.Name, req.Ref, err)
		}
		if err := req.admits(pr, h); err != nil {
			return err
		}
	}
	repo, err := g.Own.open(ctx, p)
	if err != nil {
		return err
	}
	if req.Ref == forge.RefFull {
		if err := g.Own.fetch(ctx, repo, url, "+"+req.Commit+":"+ownCommitRef); err != nil {
			return err
		}
	}
	ref := localHeads + string(req.Ref)
	_, err = g.Own.git(ctx, repo, nil, "push", "--quiet", "--no-verify", "--force-with-lease="+ref+":"+req.Expect, "--",
		url, req.Commit+":"+ref)
	return pushError(err)
}

// check refuses a push that names no ref of fanind's, no full commit ids or not the PRs the commit is made of.
func (r RefPush) check(base string) error {
	if err := r.Ref.Check(base); err != nil {
		return err
	}
	if !forge.IsCommitID(r.Commit) || r.Expect != "" && !forge.IsCommitID(r.Expect) {
		return fmt.Errorf("%w: push %q over %q to %s; pass full commit ids", forge.ErrInvalidRequest, r.Commit, r.Expect,
			r.Ref)
	}
	if len(r.Heads) == 0 {
		return fmt.Errorf("%w: push %s to %s without a PR; name every PR it is made of", forge.ErrInvalidRequest, r.Commit,
			r.Ref)
	}
	for _, h := range r.Heads {
		if h.Number <= 0 || !forge.IsCommitID(h.Head) {
			return fmt.Errorf("%w: push to %s for PR %d at %q; pass its number and full head", forge.ErrInvalidRequest, r.Ref,
				h.Number, h.Head)
		}
	}
	if r.Ref == forge.RefFull && (len(r.Heads) != 1 || r.Heads[0].Head != r.Commit) {
		return fmt.Errorf("%w: push %s to %s; it takes the head of one PR", forge.ErrInvalidRequest, r.Commit, r.Ref)
	}
	return nil
}

// admits refuses the push when pr is a fork's, not open, at another head than h or made from the ref itself.
func (r RefPush) admits(pr forge.PR, h PRHead) error {
	if err := forge.OwnHead(pr); err != nil {
		return err
	}
	switch {
	case pr.State != forge.StateOpen:
		return fmt.Errorf("%w: PR %d is %s; nothing is pushed to %s", forge.ErrNotOpen, h.Number, pr.State, r.Ref)
	case pr.HeadSHA != h.Head:
		return fmt.Errorf("%w: PR %d is at %s, not at %s", forge.ErrHeadMoved, h.Number, pr.HeadSHA, h.Head)
	case pr.HeadBranch == string(r.Ref):
		return fmt.Errorf("%w: PR %d has %s as its branch; rename the branch", forge.ErrInvalidRequest, h.Number, r.Ref)
	}
	return nil
}

// originURL is the URL of origin in p's checkout.
func (g GitBranchWork) originURL(ctx context.Context, p config.Project) (string, error) {
	url, err := GitBranchWork{Runner: RunnerOn(g.Runner, p)}.git(ctx, p.Path, "remote", "get-url", "origin")
	return strings.TrimSpace(url), err
}

// open returns the path of p's own repo and creates it on the first use.
func (o *OwnRepos) open(ctx context.Context, p config.Project) (string, error) {
	repo := filepath.Join(o.Dir, p.Name+".git")
	_, err := o.git(ctx, repo, ownEnv(), "init", "--quiet", "--bare", "--template=", repo)
	return repo, err
}

// fetch brings refspecs of url into repo; it keeps the user's git config, which holds the credentials.
func (o *OwnRepos) fetch(ctx context.Context, repo, url string, refspecs ...string) error {
	args := append([]string{gitFetch, "--quiet", "--no-tags", "--", url}, refspecs...)
	_, err := o.git(ctx, repo, nil, args...)
	return err
}

// isolated runs git in repo without the user's and the system's config and attributes.
func (o *OwnRepos) isolated(repo string) gitRun {
	return func(ctx context.Context, args ...string) (string, error) { return o.git(ctx, repo, ownEnv(), args...) }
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
