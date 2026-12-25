package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// RemoteRefPrefix holds, in a remote project's mirror, the run branches fetched from the host's worktrees (RH-23).
const RemoteRefPrefix = "refs/fanin/remote/"

// localHeads is where a local run's branch lives in the project's checkout.
const localHeads = "refs/heads/"

// The fanin_push delivery's errors; match them with errors.Is.
var (
	// ErrPushFetch is a run branch fanind could not read: no host, no worktree, a failed fetch or no commit.
	ErrPushFetch = errors.New("sched: cannot fetch the run's branch")
	// ErrPushRejected is a push origin refused, such as a non-fast-forward; it is never forced.
	ErrPushRejected = errors.New("sched: push rejected")
)

// PushPRBody is the body of a PR a first fanin_push opens when the worker gave none.
func PushPRBody(req PushRequest) string {
	return fmt.Sprintf("Pushed by fanind through %s for task %s, run %s.", PushToolName, req.Task.ID, req.Run.ID)
}

// PushForge is what a delivery reads from, opens and edits on the forge; it can also tell a protected branch (RH-24).
type PushForge interface {
	OCForge
	forge.BranchProtection
	forge.PRText
	PR(ctx context.Context, repo string, number int) (forge.PR, error)
}

// BranchDelivery is the Deliverer of fanin_push: it fetches a remote run's branch from the host's worktree into the
// project's mirror (a local run's is in the checkout), uploads a remote run's new Git LFS objects, pushes the branch to
// origin fast-forward only with the control host's credential and opens its PR or reuses it with the text given. The
// host then gets only the refs origin has (RH-23, RH-25, RH-39, RH-47).
type BranchDelivery struct {
	// Local runs git on the control host.
	Local runtime.Runner
	// Forge is the forge client of a project.
	Forge func(ctx context.Context, p config.Project) (PushForge, error)
	// Repo is a project's owner/name on its forge.
	Repo func(ctx context.Context, p config.Project) (string, error)
	// PRURL is the web link of PR n of repo.
	PRURL func(p config.Project, repo string, n int) string
	// Mirror is the control-side mirror of a remote project; empty refuses the delivery.
	Mirror func(p config.Project) string
	// Host is the worker host a remote project names.
	Host func(name string) (mirror.Host, error)
	// Feed makes origin/<base> and origin/<branch> current in a remote project's clone after a push.
	Feed BaseFeed
	// Worktree is the worktree path of a run of task with hint (WorktreeOf).
	Worktree func(ctx context.Context, p config.Project, task model.Task, hint string) (string, bool, error)
}

var _ Deliverer = BranchDelivery{}

// Deliver pushes req.Branch and answers its head and its open PR; every failed step is an error naming it.
func (d BranchDelivery) Deliver(ctx context.Context, req PushRequest) (faninmcp.PushAnswer, error) {
	p, branch := req.Project, req.Branch
	client, err := d.Forge(ctx, p)
	if err != nil {
		return faninmcp.PushAnswer{}, fmt.Errorf("sched: forge of project %s for the push of %s: %w", p.Name, branch, err)
	}
	if err := d.refuseProtected(ctx, client, p, branch); err != nil {
		return faninmcp.PushAnswer{}, err
	}
	dir, ref, sha, err := d.source(ctx, req)
	if err != nil {
		return faninmcp.PushAnswer{}, err
	}
	git := func(ctx context.Context, args ...string) (string, error) { return gitAt(ctx, d.Local, dir, args...) }
	title, body := req.Title, req.Body
	if body == "" {
		body = PushPRBody(req)
	}
	pr, opened, err := prStep{git: git, forge: client, repo: d.Repo, rejected: ErrPushRejected}.deliver(ctx, p, ref,
		branch, title, body)
	if isRemote(p) && errors.Is(err, ErrPushRejected) {
		return faninmcp.PushAnswer{}, d.rejected(ctx, p, branch, err)
	}
	if err != nil {
		return faninmcp.PushAnswer{}, err
	}
	updated := !opened && strings.TrimSpace(req.Body) != ""
	if updated {
		if err := setPRText(ctx, client, pr, req.Title, req.Body); err != nil {
			return faninmcp.PushAnswer{}, err
		}
	}
	if isRemote(p) {
		if err := d.feedBack(ctx, p, branch); err != nil {
			return faninmcp.PushAnswer{}, err
		}
	}
	return faninmcp.PushAnswer{Pushed: sha, PR: pr.Number, URL: d.PRURL(p, pr.Repo, pr.Number),
		Opened: opened, Updated: updated}, nil
}

// rejected is the refusal of a push over a newer origin/<branch>, which is fed to the host so the worker can merge it.
func (d BranchDelivery) rejected(ctx context.Context, p config.Project, branch string, cause error) error {
	if err := d.feedBack(ctx, p, branch); err != nil {
		return fmt.Errorf("%w; %w", cause, err)
	}
	return fmt.Errorf("%w; origin/%s is up to date in the worktree now: merge it, then call %s again", cause, branch,
		PushToolName)
}

// feedBack feeds origin's branch and base to the host's clone, so what is pushed counts as pushed there (RH-39).
func (d BranchDelivery) feedBack(ctx context.Context, p config.Project, branch string) error {
	if d.Feed == nil {
		return fmt.Errorf("%w: project %s on host %s; wire BranchDelivery.Feed", ErrNoBaseFeed, p.Name, p.Host)
	}
	if err := d.Feed.Feed(ctx, p, p.Base, branch); err != nil {
		return fmt.Errorf("sched: feed origin/%s back to host %s: %w; call %s again", branch, p.Host, err, PushToolName)
	}
	return nil
}

// refuseProtected refuses a branch the forge protects, before anything is fetched or pushed (RH-24).
func (d BranchDelivery) refuseProtected(ctx context.Context, client PushForge, p config.Project, branch string) error {
	repo, err := d.Repo(ctx, p)
	if err != nil {
		return fmt.Errorf("sched: repo of project %s for the push of %s: %w", p.Name, branch, err)
	}
	protected, err := client.BranchProtected(ctx, repo, branch)
	if err != nil {
		return fmt.Errorf("sched: protection of branch %s on %s: %w", branch, repo, err)
	}
	if protected {
		return fmt.Errorf("%w: branch %q is protected on %s; commit on a branch of its own and push that",
			faninmcp.ErrPushRefused, branch, repo)
	}
	return nil
}

// PushTree pushes src of the worktree at tree on p's host to origin's branch through the mirror, never forced, and
// feeds the branch back. It is the push of fanind's own git work in a remote worktree (RH-39).
func (d BranchDelivery) PushTree(ctx context.Context, p config.Project, tree, src, branch string) error {
	dir, err := d.fetchTree(ctx, p, tree, src, branch)
	if err != nil {
		return err
	}
	if err := d.carryLFS(ctx, p, tree, dir, branch); err != nil {
		return err
	}
	if _, err := gitAt(ctx, d.Local, dir, "push", "-q", "origin", RemoteRefPrefix+branch+":"+localHeads+branch); err != nil {
		return fmt.Errorf("sched: push %s of project %s from its mirror: %w", branch, p.Name, err)
	}
	return d.feedBack(ctx, p, branch)
}

// source is the repository and the ref the branch is pushed from, and its head. A remote run's branch is fetched into the
// mirror first, and its LFS objects are at origin when source returns.
func (d BranchDelivery) source(ctx context.Context, req PushRequest) (dir, ref, sha string, err error) {
	p, branch := req.Project, req.Branch
	dir, ref = p.Path, localHeads+branch
	var tree string
	if isRemote(p) {
		if tree, err = d.tree(ctx, req); err != nil {
			return "", "", "", err
		}
		if dir, err = d.fetchTree(ctx, p, tree, ref, branch); err != nil {
			return "", "", "", err
		}
		ref = RemoteRefPrefix + branch
	}
	if sha, err = gitAt(ctx, d.Local, dir, "rev-parse", "--verify", ref+"^{commit}"); err != nil {
		return "", "", "", fmt.Errorf("%w: rev-parse %s in %s: %w; commit on %s before calling %s",
			ErrPushFetch, ref, dir, err, branch, PushToolName)
	}
	if isRemote(p) {
		if err = d.carryLFS(ctx, p, tree, dir, branch); err != nil {
			return "", "", "", err
		}
	}
	return dir, ref, strings.TrimSpace(sha), nil
}

// tree is the worktree of the run on the host.
func (d BranchDelivery) tree(ctx context.Context, req PushRequest) (string, error) {
	p, branch := req.Project, req.Branch
	tree, ok, err := d.Worktree(ctx, p, req.Task, req.Run.Hint)
	if err != nil {
		return "", fmt.Errorf("sched: worktree of task %s for the push of %s: %w", req.Task.ID, branch, err)
	}
	if !ok || tree == "" {
		return "", fmt.Errorf("%w: task %s has no worktree on host %s; report blocked env_broken", ErrPushFetch,
			req.Task.ID, p.Host)
	}
	return tree, nil
}

// fetchTree fetches src of the worktree at tree on p's host into RemoteRefPrefix+branch of the mirror and returns the
// mirror; git reads the worktree over ssh, so nothing is written on the host.
func (d BranchDelivery) fetchTree(ctx context.Context, p config.Project, tree, src, branch string) (string, error) {
	host, err := d.Host(p.Host)
	if err != nil {
		return "", fmt.Errorf("%w: project %s: host %s: %w; set the host's address in hosts.yaml", ErrPushFetch,
			p.Name, p.Host, err)
	}
	dir := d.Mirror(p)
	if dir == "" {
		return "", fmt.Errorf("%w: project %s on host %s has no mirror; wire the mirror directory", ErrPushFetch,
			p.Name, host.Name)
	}
	argv := []string{gitBin, "-C", dir, "fetch", "-q", host.Address + ":" + tree,
		"+" + src + ":" + RemoteRefPrefix + branch}
	if _, err := d.Local.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.GitLimit("fetch"),
		Env: []string{mirror.EnvSSHCommand + "=" + host.SSHCommand}}); err != nil {
		return "", fmt.Errorf("%w: fetch %s from %s:%s into %s: %w; check the host's ssh access and that the branch "+
			"has a commit", ErrPushFetch, branch, host.Address, tree, dir, err)
	}
	return dir, nil
}

// prStep is the push and PR step OCPush and BranchDelivery share: ref goes to origin's branch with no force, then
// the branch's own open PR, never a fork's, is reused or one is opened with title (else ref's subject) and body.
type prStep struct {
	git   func(ctx context.Context, args ...string) (string, error)
	forge OCForge
	repo  func(ctx context.Context, p config.Project) (string, error)
	// rejected is wrapped by a refused push.
	rejected error
}

// deliver pushes and answers the PR and whether it opened it.
func (s prStep) deliver(ctx context.Context, p config.Project, ref, branch, title, body string) (OCPR, bool, error) {
	if _, err := s.git(ctx, "push", "-q", "origin", ref+":"+localHeads+branch); err != nil {
		return OCPR{}, false, fmt.Errorf("%w: push of %s refused (it is never forced); the worker must not rewrite its "+
			"branch: %w", s.rejected, branch, err)
	}
	repo, err := s.repo(ctx, p)
	if err != nil {
		return OCPR{}, false, fmt.Errorf("sched: repo of project %s: %w", p.Name, err)
	}
	open, err := s.forge.ListOpen(ctx, repo)
	if err != nil {
		return OCPR{}, false, fmt.Errorf("sched: list the open PRs of %s: %w", repo, err)
	}
	for _, pr := range open {
		if pr.HeadBranch == branch && !pr.Fork {
			return OCPR{Repo: repo, Number: pr.Number}, false, nil
		}
	}
	if title == "" {
		subject, err := s.git(ctx, "log", "-1", "--format=%s", ref)
		if err != nil {
			return OCPR{}, false, fmt.Errorf("sched: subject of %s: %w", branch, err)
		}
		title = strings.TrimSpace(subject)
	}
	n, err := s.forge.Open(ctx, forge.OpenRequest{Repo: repo, Head: branch, Base: p.Base, Title: title, Body: body})
	if err != nil {
		return OCPR{}, false, fmt.Errorf("sched: open the PR of %s on %s: %w", branch, repo, err)
	}
	return OCPR{Repo: repo, Number: n}, true, nil
}

// gitAt runs git in dir and returns its stdout.
func gitAt(ctx context.Context, r runtime.Runner, dir string, args ...string) (string, error) {
	res, err := r.Run(ctx, runtime.Cmd{Argv: append([]string{gitBin, "-C", dir}, args...), Timeout: runtime.GitLimit(args...)})
	if err != nil {
		return "", err
	}
	return string(res.Stdout), nil
}
