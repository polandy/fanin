package sched

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// ScopeChecks posts fanin/scope on head of PR pr of p from the task's allowed paths and prompt and returns the
// verdict it posted (SCENARIOS SC-2, SC-21).
type ScopeChecks interface {
	PostScope(ctx context.Context, p config.Project, pr int, head string, task model.Task) (scope.Verdict, error)
}

const (
	// scopeImpliedQuestion is the question of the decision fanind records for the files the task's scope implies.
	scopeImpliedQuestion = "count %s as inside the allowed_paths of %s?"
	// scopeImpliedWhy leads the reason of that decision.
	scopeImpliedWhy = "no guard path, workflow or CI file; implied by the task's own scope: "
)

// recordImplied records one fanind decision on run for the files its task's scope implies (SCENARIOS SC-24).
func (s *Scheduler) recordImplied(ctx context.Context, run model.Run, implied []scope.Implied) error {
	if len(implied) == 0 {
		return nil
	}
	files := strings.Join(scope.ImpliedPaths(implied), ", ")
	question := fmt.Sprintf(scopeImpliedQuestion, files, run.TaskID)
	why := scopeImpliedWhy
	for i, im := range implied {
		if i > 0 {
			why += "; "
		}
		why += im.Path + " (" + string(im.Rule) + ")"
	}
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AddDecision(ctx, model.Decision{TaskID: run.TaskID, RunID: run.ID, Question: question,
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}, Chosen: 0, Why: why,
			DecidedBy: model.ActorFanind})
		return err
	})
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
			return s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
		}
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.headStep(ctx, log, p, run.TaskID, func(ctx context.Context) {
		verdict, err := s.d.Scopes.PostScope(ctx, p, pr, head.HeadSHA, task)
		state := verdict.State
		var outside []string
		var filesErr error
		if err == nil && state != forge.StatusSuccess && r != nil {
			var facts scope.Facts
			if facts, filesErr = s.prScopeFacts(ctx, p, task); filesErr == nil {
				outside, filesErr = prFilesOutside(ctx, r, target, facts)
			}
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			switch {
			case err != nil:
				err = s.askOwnerErr(ctx, p, run, model.StopGate, err, fmt.Sprintf("%s%s: %s not posted: %v", GateErrorDetail, ref,
					scope.Context, err))
			case filesErr != nil:
				err = s.askOwnerErr(ctx, p, run, model.StopGate, filesErr, fmt.Sprintf(scopeFilesDetail, ref)+filesErr.Error())
			case len(outside) > 0:
				log.InfoContext(ctx, "sched: fanin scope red", "pr", pr, "head", head.HeadSHA, "outside", outside)
				err = s.widenOrAsk(ctx, p, run, outside, head.HeadSHA, fmt.Sprintf(widenWhyGate, pr), entryGate)
			default:
				log.InfoContext(ctx, "sched: fanin scope posted", "pr", pr, "head", head.HeadSHA, "state", state)
				if err = s.recordImplied(ctx, run, verdict.Implied); err == nil {
					err = s.startGate(ctx, p, run, pr, withScope(head, state, s.d.Clock.Now()))
				}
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
// paths; without a PR it does nothing. A reported done_pr run of a running task, or one a head move brought here, is
// gated with the new status (SCENARIOS SC-3, SC-4, SC-7, GH-104).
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
		return s.repostFailed(ctx, p, run, ref, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, id, run.ID)
	s.headStep(ctx, log, p, id, func(ctx context.Context) {
		head, err := r.PR(ctx, target.Repo, target.Number)
		var verdict scope.Verdict
		if err == nil {
			verdict, err = s.d.Scopes.PostScope(ctx, p, pr, head.HeadSHA, task)
		}
		state := verdict.State
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, id) {
				return
			}
			if err == nil {
				log.InfoContext(ctx, "sched: fanin scope posted again", "pr", pr, "head", head.HeadSHA, "state", state)
				err = s.gateReposted(ctx, p, id, pr, withScope(head, state, s.d.Clock.Now()))
				if err == nil && s.scopeOwed[id] {
					delete(s.scopeOwed, id)
					err = s.armRegate(ctx, p, id, s.d.Clock.Now())
				}
			} else {
				err = s.repostFailed(ctx, p, run, ref, err, fmt.Sprintf("%s%s: %s not posted after the widening: %v",
					GateErrorDetail, ref, scope.Context, err))
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: post the widened scope of %s of %s: %w", ref, id, err))
			}
		})
	})
	return nil
}

// gateReposted gates head of PR pr when the task is running and its latest run reported done_pr on it or a head move
// opened its turn; the gate goes on with no worker run and no question (SCENARIOS SC-4, SC-6, GH-104).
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
	reported := run.State == model.RunReported && holdsPR(run) && run.Result.PR == pr
	if task.State != model.TaskRunning || run.State.Terminal() || !reported && !s.headTurnOpen(run) {
		return nil
	}
	return s.startGate(ctx, p, run, pr, head)
}
