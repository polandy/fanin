package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ErrPusherDeps is a Pusher built without one of its collaborators.
var ErrPusherDeps = errors.New("sched: incomplete pusher deps")

// protectedBranches are never pushed for a run, whatever the project's base.
var protectedBranches = []string{"main", "master"}

// PushRuns checks a run's token and answers the run and its task (internal/report).
type PushRuns interface {
	Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error)
}

// PushHeads reads a worktree's checkout; GitBranchWork is the real one.
type PushHeads interface {
	Head(ctx context.Context, tree string) (string, error)
	HeadCommit(ctx context.Context, tree string) (string, error)
}

// HeadCommit is the commit tree has checked out (RH-22).
func (g GitBranchWork) HeadCommit(ctx context.Context, tree string) (string, error) {
	out, err := g.git(ctx, tree, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// PushStore records a run's branch; *store.Store is the real one.
type PushStore interface {
	Transition(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) error
}

// PushGuard runs the push guard's tier on the run's worktree tree; an error refuses the push (RH-22). The string is a
// note for the worker that refuses nothing (SCENARIOS SC-57, GD-17).
type PushGuard interface {
	Check(ctx context.Context, p config.Project, id model.RunID, token, tree string) (string, error)
}

// PushRequest is one checked delivery: Branch is the run's registered branch, Title and Body the PR text a first
// push opens the PR with (empty takes the defaults) and a later one sets on it (an empty Body leaves it).
type PushRequest struct {
	Project config.Project
	Task    model.Task
	Run     model.Run
	Branch  string
	Title   string
	Body    string
}

// Deliverer pushes a checked branch without force and opens or reuses its PR (docs/dev/spec/remote-hosts.md,
// Delivery). The Pusher has checked the branch before.
type Deliverer interface {
	Deliver(ctx context.Context, req PushRequest) (faninmcp.PushAnswer, error)
}

// NoDeliverer refuses every delivery, so fanin_push fails closed where fanind has no delivery wired.
type NoDeliverer struct{}

// Deliver returns faninmcp.ErrPushNotDelivered.
func (NoDeliverer) Deliver(_ context.Context, req PushRequest) (faninmcp.PushAnswer, error) {
	return faninmcp.PushAnswer{}, fmt.Errorf("%w: fanind has no push delivery for %s yet; push with git push if "+
		"you can, else report blocked env_broken", faninmcp.ErrPushNotDelivered, req.Branch)
}

// DecisionReader reads which recorded decisions the description of PR pr does not carry (SCENARIOS AW-66, AW-73); a
// read that fails or is slow is an error the caller logs and goes on from.
type DecisionReader interface {
	Missing(ctx context.Context, run model.Run, pr int) (model.DescriptionRead, error)
}

// PusherDeps are the Pusher's collaborators; all are required except Log.
type PusherDeps struct {
	Runs      PushRuns
	Config    config.Source
	Deliverer Deliverer
	// Worktree is the worktree path of a run of task with hint (WorktreeOf).
	Worktree func(ctx context.Context, p config.Project, task model.Task, hint string) (string, bool, error)
	// Heads reads a local worktree, HostHeads one on the named worker host.
	Heads     PushHeads
	HostHeads func(host string) (PushHeads, error)
	Store     PushStore
	Guard     PushGuard
	// Decisions names the missing decisions in the answer; nil names none (SCENARIOS AW-73).
	Decisions DecisionReader
	// Log defaults to slog.Default.
	Log *slog.Logger
}

// Pusher serves fanin_push: it checks the run token and the branch, runs the Guard, then hands the push to the
// Deliverer.
type Pusher struct{ d PusherDeps }

// NewPusher returns the Pusher; a missing collaborator is ErrPusherDeps.
func NewPusher(d PusherDeps) (*Pusher, error) {
	if d.Runs == nil || d.Config == nil || d.Deliverer == nil || d.Worktree == nil || d.Heads == nil || d.HostHeads == nil ||
		d.Store == nil || d.Guard == nil {
		return nil, fmt.Errorf("%w: set Runs, Config, Deliverer, Worktree, Heads, HostHeads, Store and Guard on sched.PusherDeps",
			ErrPusherDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Pusher{d: d}, nil
}

// Push checks the run token (RH-35) and that in.Branch is the run's own branch and neither the base, main nor
// master (RH-36), registering a local run's branch first if it has none, then runs the Guard (RH-22: a refusal is
// faninmcp.ErrPushRefused) and delivers it; a Deliverer's ErrPushRefused
// stays a refusal, any other error or an answer without a PR is faninmcp.ErrPushNotDelivered (RH-37).
func (p *Pusher) Push(ctx context.Context, id model.RunID, token string, in faninmcp.Push) (faninmcp.PushAnswer, error) {
	run, task, err := p.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.PushAnswer{}, err
	}
	proj, ok := p.d.Config.Current().Project(task.Project)
	if !ok {
		return faninmcp.PushAnswer{}, fmt.Errorf("%w: project %q of task %q is not configured; report blocked "+
			"env_broken", faninmcp.ErrPushRefused, task.Project, task.ID)
	}
	proj = OnTaskHost(proj, task)
	if run.Branch == "" && !isRemote(proj) {
		if run.Branch, err = p.register(ctx, proj, task, run, in.Branch); err != nil {
			return faninmcp.PushAnswer{}, err
		}
	} else if err := checkPushBranch(in.Branch, run.Branch, proj.Base); err != nil {
		return faninmcp.PushAnswer{}, err
	}
	log := p.d.Log.With("task_id", string(task.ID), "run_id", string(id), "project", proj.Name)
	note, err := p.check(ctx, proj, task, run, token)
	if err != nil {
		log.WarnContext(ctx, "sched: push refused by the guard", "branch", run.Branch, "err", err)
		return faninmcp.PushAnswer{}, err
	}
	res, err := p.d.Deliverer.Deliver(ctx, PushRequest{Project: proj, Task: task, Run: run, Branch: run.Branch,
		Title: in.Title, Body: in.Body})
	if err != nil {
		log.WarnContext(ctx, "sched: push not delivered", "branch", run.Branch, "err", err)
		if errors.Is(err, faninmcp.ErrPushNotDelivered) || errors.Is(err, faninmcp.ErrPushRefused) {
			return faninmcp.PushAnswer{}, err
		}
		return faninmcp.PushAnswer{}, fmt.Errorf("%w: branch %s: %w", faninmcp.ErrPushNotDelivered, run.Branch, err)
	}
	if res.PR <= 0 || res.URL == "" {
		return faninmcp.PushAnswer{}, fmt.Errorf("%w: branch %s: the delivery answered PR %d and URL %q", faninmcp.ErrPushNotDelivered,
			run.Branch, res.PR, res.URL)
	}
	log.InfoContext(ctx, "sched: push delivered", "branch", run.Branch, "pr", res.PR, "opened", res.Opened)
	res.Note = note
	res.Missing = p.missing(ctx, log, run, res.PR)
	return res, nil
}

// missing is what the description of pr misses; an unread description names nothing and is logged (SCENARIOS AW-73).
func (p *Pusher) missing(ctx context.Context, log *slog.Logger, run model.Run, pr int) string {
	if p.d.Decisions == nil {
		return ""
	}
	read, err := p.d.Decisions.Missing(ctx, run, pr)
	if err != nil {
		log.WarnContext(ctx, "sched: PR description unread, the push names no missing decisions", "pr", pr, "err", err)
		return ""
	}
	if len(read.Missing) == 0 {
		return ""
	}
	return faninmcp.MissingDecisionsText(read.Missing)
}

// check runs the Guard on the run's worktree, which must have the run's branch checked out at one commit before and
// after it, and returns its note; every failure is faninmcp.ErrPushRefused.
func (p *Pusher) check(ctx context.Context, proj config.Project, task model.Task, run model.Run, token string) (string, error) {
	tree, ok, err := p.d.Worktree(ctx, proj, task, run.Hint)
	if err != nil {
		return "", fmt.Errorf("%w: branch %q: cannot resolve the run's worktree: %w; report blocked env_broken",
			faninmcp.ErrPushRefused, run.Branch, err)
	}
	if !ok || tree == "" {
		return "", fmt.Errorf("%w: branch %q: the run has no worktree to check; report blocked env_broken",
			faninmcp.ErrPushRefused, run.Branch)
	}
	heads := p.d.Heads
	if isRemote(proj) {
		if heads, err = p.d.HostHeads(proj.Host); err != nil {
			return "", fmt.Errorf("%w: branch %q: cannot read host %q: %w; report blocked env_broken",
				faninmcp.ErrPushRefused, run.Branch, proj.Host, err)
		}
	}
	before, err := checkedOut(ctx, heads, tree, run.Branch)
	if err != nil {
		return "", err
	}
	note, err := p.d.Guard.Check(ctx, proj, run.ID, token, tree)
	if err != nil {
		if errors.Is(err, faninmcp.ErrPushRefused) {
			return "", err
		}
		return "", fmt.Errorf("%w: branch %q: %w", faninmcp.ErrPushRefused, run.Branch, err)
	}
	after, err := checkedOut(ctx, heads, tree, run.Branch)
	if err != nil {
		return "", err
	}
	if after != before {
		return "", fmt.Errorf("%w: branch %q moved from %s to %s while the checks ran; call fanin_push again",
			faninmcp.ErrPushRefused, run.Branch, before, after)
	}
	return note, nil
}

// checkedOut is the head commit of tree, which must have branch checked out: the tier checks the tree, the delivery
// pushes the branch.
func checkedOut(ctx context.Context, heads PushHeads, tree, branch string) (string, error) {
	const fix = "check it out and call fanin_push again"
	found, err := heads.Head(ctx, tree)
	if err != nil {
		return "", fmt.Errorf("%w: branch %q: no branch found in the run's worktree %s (detached head or unreadable): "+
			"%w; %s", faninmcp.ErrPushRefused, branch, tree, err, fix)
	}
	if found != branch {
		return "", fmt.Errorf("%w: branch %q: the run's worktree %s has %q checked out; %s", faninmcp.ErrPushRefused,
			branch, tree, found, fix)
	}
	sha, err := heads.HeadCommit(ctx, tree)
	if err != nil {
		return "", fmt.Errorf("%w: branch %q: cannot read the head of %s: %w; %s", faninmcp.ErrPushRefused, branch,
			tree, err, fix)
	}
	return sha, nil
}

// pushByHand is the way on for a local run whose branch cannot be registered.
const pushByHand = "push with git push and report done_pr"

// register stores named as the branch of a local run that has none, only when the run's worktree has it checked
// out and it is pushable (RH-36); the worker's word alone never counts.
func (p *Pusher) register(ctx context.Context, proj config.Project, task model.Task, run model.Run,
	named string) (string, error) {
	tree, ok, err := p.d.Worktree(ctx, proj, task, run.Hint)
	if err != nil {
		return "", fmt.Errorf("%w: branch %q: cannot resolve the run's worktree: %w; %s", faninmcp.ErrPushRefused,
			named, err, pushByHand)
	}
	if !ok || tree == "" {
		return "", fmt.Errorf("%w: branch %q: the run has no worktree; %s", faninmcp.ErrPushRefused, named, pushByHand)
	}
	found, err := p.d.Heads.Head(ctx, tree)
	if err != nil {
		return "", fmt.Errorf("%w: branch %q: no branch found in the run's worktree %s (detached head or unreadable): "+
			"%w; %s", faninmcp.ErrPushRefused, named, tree, err, pushByHand)
	}
	if found != named {
		return "", fmt.Errorf("%w: branch %q: the run's worktree %s has %q checked out; %s", faninmcp.ErrPushRefused,
			named, tree, found, pushByHand)
	}
	if err := checkPushBranch(named, found, proj.Base); err != nil {
		return "", err
	}
	if err := p.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunBranch(ctx, run.ID, found)
	}); err != nil {
		return "", fmt.Errorf("sched: register branch %s of run %s: %w", found, run.ID, err)
	}
	return found, nil
}

// checkPushBranch refuses every branch but the run's own, and the run's own when it is the base, main or master.
func checkPushBranch(branch, own, base string) error {
	switch {
	case own == "":
		return fmt.Errorf("%w: the run has no branch registered; report blocked env_broken", faninmcp.ErrPushRefused)
	case branch != own:
		return fmt.Errorf("%w: branch %q is not this run's branch %q; name your own branch %s, never another, a "+
			"refspec or a forced one", faninmcp.ErrPushRefused, branch, own, own)
	case own == base:
		return fmt.Errorf("%w: branch %q is the project's base; commit on a branch of its own and push that",
			faninmcp.ErrPushRefused, own)
	}
	for _, b := range protectedBranches {
		if own == b {
			return fmt.Errorf("%w: branch %q is protected; commit on a branch of its own and push that",
				faninmcp.ErrPushRefused, own)
		}
	}
	return nil
}
