package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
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

// PushRequest is one checked delivery: Branch is the run's registered branch, Title and Body the PR text a first
// push opens the PR with (empty takes the defaults).
type PushRequest struct {
	Project config.Project
	Task    model.Task
	Run     model.Run
	Branch  string
	Title   string
	Body    string
}

// Deliverer pushes a checked branch without force and opens or reuses its PR (docs/dev/spec/remote-hosts.md,
// Delivery). It runs the push guard's tier and refuses a branch the forge protects.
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

// PusherDeps are the Pusher's collaborators; all are required except Log.
type PusherDeps struct {
	Runs      PushRuns
	Config    config.Source
	Deliverer Deliverer
	// Stacks reads a run's stack relation: a stacked run gets no PR before its predecessor merged (CH-84); nil has none.
	Stacks PushStacks
	// Log defaults to slog.Default.
	Log *slog.Logger
}

// PushStacks reads the stack relation of a run.
type PushStacks interface {
	RunStack(ctx context.Context, id model.RunID) (model.RunStack, bool, error)
}

// Pusher serves fanin_push: it checks the run token and the branch, then hands the push to the Deliverer.
type Pusher struct{ d PusherDeps }

// NewPusher returns the Pusher; a missing collaborator is ErrPusherDeps.
func NewPusher(d PusherDeps) (*Pusher, error) {
	if d.Runs == nil || d.Config == nil || d.Deliverer == nil {
		return nil, fmt.Errorf("%w: set Runs, Config and Deliverer on sched.PusherDeps", ErrPusherDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Pusher{d: d}, nil
}

// Push checks the run token (RH-35) and that in.Branch is the run's own branch and neither the base, main nor
// master (RH-36), then delivers it; a Deliverer error or an answer without a PR is faninmcp.ErrPushNotDelivered (RH-37).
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
	if err := checkPushBranch(in.Branch, run.Branch, proj.Base); err != nil {
		return faninmcp.PushAnswer{}, err
	}
	if p.d.Stacks != nil {
		st, ok, err := p.d.Stacks.RunStack(ctx, id)
		if err != nil {
			return faninmcp.PushAnswer{}, fmt.Errorf("sched: %w", err)
		}
		if ok && st.Ended == "" {
			return faninmcp.PushAnswer{}, fmt.Errorf("%w: fanin_push opens a PR, but %s is stacked on PR #%d of task %s, "+
				"which has not merged; push with git push and report pushed", faninmcp.ErrPushRefused, in.Branch, st.PR, st.On)
		}
	}
	log := p.d.Log.With("task_id", string(task.ID), "run_id", string(id), "project", proj.Name)
	res, err := p.d.Deliverer.Deliver(ctx, PushRequest{Project: proj, Task: task, Run: run, Branch: run.Branch,
		Title: in.Title, Body: in.Body})
	if err != nil {
		log.WarnContext(ctx, "sched: push not delivered", "branch", run.Branch, "err", err)
		if errors.Is(err, faninmcp.ErrPushNotDelivered) {
			return faninmcp.PushAnswer{}, err
		}
		return faninmcp.PushAnswer{}, fmt.Errorf("%w: branch %s: %w", faninmcp.ErrPushNotDelivered, run.Branch, err)
	}
	if res.PR <= 0 || res.URL == "" {
		return faninmcp.PushAnswer{}, fmt.Errorf("%w: branch %s: the delivery answered PR %d and URL %q", faninmcp.ErrPushNotDelivered,
			run.Branch, res.PR, res.URL)
	}
	log.InfoContext(ctx, "sched: push delivered", "branch", run.Branch, "pr", res.PR, "opened", res.Opened)
	return res, nil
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
