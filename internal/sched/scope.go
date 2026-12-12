package sched

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// ScopeChecks posts fanin/scope on head of PR pr of p from the task's allowed paths and returns the state it
// posted (SCENARIOS SC-2).
type ScopeChecks interface {
	PostScope(ctx context.Context, p config.Project, pr int, head string, allowed []string) (forge.StatusState, error)
}

// scopeHead posts fanin/scope on the head in the background, then starts the gate from the head with that status;
// a red scope on files outside it goes to widenOrAsk instead, and a scope that cannot be posted asks the owner and
// never gates (SCENARIOS SC-2, SC-4, SC-5).
func (s *Scheduler) scopeHead(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head forge.PR) error {
	ref := "#" + strconv.Itoa(pr)
	var r gate.Reader
	var target gate.Target
	if s.d.Gates != nil && len(task.AllowedPaths) > 0 {
		var err error
		if r, target, err = s.d.Gates.For(ctx, p, pr); err != nil {
			return s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
		}
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		state, err := s.d.Scopes.PostScope(ctx, p, pr, head.HeadSHA, task.AllowedPaths)
		var outside []string
		var filesErr error
		if err == nil && state != forge.StatusSuccess && r != nil {
			outside, filesErr = prFilesOutside(ctx, r, target, task.AllowedPaths)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			switch {
			case err != nil:
				err = s.askOwnerErr(ctx, p, run, err, fmt.Sprintf("%s%s: %s not posted: %v", GateErrorDetail, ref,
					scope.Context, err))
			case filesErr != nil:
				err = s.askOwnerErr(ctx, p, run, filesErr, fmt.Sprintf(scopeFilesDetail, ref)+filesErr.Error())
			case len(outside) > 0:
				log.InfoContext(ctx, "sched: fanin scope red", "pr", pr, "head", head.HeadSHA, "outside", outside)
				err = s.widenOrAsk(ctx, p, run, outside, fmt.Sprintf(widenWhyGate, pr), entryGate)
			default:
				log.InfoContext(ctx, "sched: fanin scope posted", "pr", pr, "head", head.HeadSHA, "state", state)
				err = s.startGate(ctx, p, run, pr, withScope(head, state, s.d.Clock.Now()))
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: scope the head of %s of %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// withScope returns head with the fanin/scope status just posted in place of any older one, so the gate's first
// read sees it.
func withScope(head forge.PR, state forge.StatusState, at time.Time) *forge.PR {
	checks := make([]forge.Check, 0, len(head.Checks)+1)
	for _, c := range head.Checks {
		if c.Name != scope.Context {
			checks = append(checks, c)
		}
	}
	cs := forge.CheckFailure
	if state == forge.StatusSuccess {
		cs = forge.CheckSuccess
	}
	checks = append(checks, forge.Check{Name: scope.Context, State: cs, UpdatedAt: at})
	head.Checks = checks
	return &head
}

// repostScope posts fanin/scope again on the current head of the PR the task holds, from its widened allowed
// paths; without a PR it does nothing. A reported done_pr run of a running task is gated with the new status
// (SCENARIOS SC-3, SC-4, SC-7).
func (s *Scheduler) repostScope(ctx context.Context, p config.Project, id model.TaskID) error {
	if s.d.Scopes == nil || s.d.Gates == nil {
		return nil
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	if task.State.Terminal() {
		return nil
	}
	pr, err := s.heldPR(ctx, task)
	if err != nil || pr == 0 {
		return err
	}
	run, err := s.latestRun(ctx, id)
	if err != nil {
		return err
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, id, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		head, err := r.PR(ctx, target.Repo, target.Number)
		var state forge.StatusState
		if err == nil {
			state, err = s.d.Scopes.PostScope(ctx, p, pr, head.HeadSHA, task.AllowedPaths)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, id) {
				return
			}
			if err == nil {
				log.InfoContext(ctx, "sched: fanin scope posted again", "pr", pr, "head", head.HeadSHA, "state", state)
				err = s.gateReposted(ctx, p, id, pr, withScope(head, state, s.d.Clock.Now()))
			} else {
				err = s.askOwner(ctx, p, run, fmt.Sprintf("%s%s: %s not posted after the widening: %v",
					GateErrorDetail, ref, scope.Context, err))
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: post the widened scope of %s of %s: %w", ref, id, err))
			}
		})
	})
	return nil
}

// gateReposted gates head of PR pr when the task is running and its latest run reported done_pr on it; the gate
// goes on with no worker run and no question (SCENARIOS SC-4, SC-6).
func (s *Scheduler) gateReposted(ctx context.Context, p config.Project, id model.TaskID, pr int,
	head *forge.PR) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	run, err := s.latestRun(ctx, id)
	if err != nil {
		return err
	}
	if task.State != model.TaskRunning || run.State != model.RunReported || run.Result == nil ||
		run.Result.Kind != model.ResultDonePR || run.Result.PR != pr {
		return nil
	}
	return s.startGate(ctx, p, run, pr, head)
}
