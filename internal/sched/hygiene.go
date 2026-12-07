package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
)

// HygieneFailedDetail leads the question of a PR whose title or branch could not be repaired.
const HygieneFailedDetail = "PR hygiene "

// hygieneKind names PR hygiene in the drain refusal log.
const hygieneKind = "pr_hygiene"

// PRHygiene repairs the title and the behind-base state of a reported PR head; *cmd/fanind's forges is the real
// one (SCENARIOS PH-1 to PH-4).
type PRHygiene interface {
	Tidy(ctx context.Context, p config.Project, task model.Task, head forge.PR) (hygiene.Report, error)
}

// hygieneHead repairs the head in the background before the scope check and the gate, so neither a review nor a
// nudge is spent on what Go fixes; a repair that fails asks the owner and never gates (SCENARIOS PH-4).
func (s *Scheduler) hygieneHead(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head forge.PR) error {
	ref := "#" + strconv.Itoa(pr)
	if err := s.refuseInDrain(ctx, p, run.TaskID, hygieneKind, ref); err != nil {
		return fmt.Errorf("sched: tidy the head of %s of %s: %w", ref, run.TaskID, err)
	}
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		rep, err := s.d.Hygiene.Tidy(ctx, p, task, head)
		next := head
		if err == nil && rep.Changed() {
			next, err = r.PR(ctx, target.Repo, target.Number)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			if err == nil {
				log.InfoContext(ctx, "sched: PR hygiene done", "pr", pr, "title", rep.Title, "merged", rep.Merged,
					"conflict", rep.Conflict)
				err = s.scopeOrGate(ctx, p, run, task, pr, next)
			} else if deferred, derr := s.deferRateLimit(ctx, p, run, ref, err); deferred {
				err = derr
			} else {
				err = s.askOwner(ctx, p, run, HygieneFailedDetail+ref+": "+err.Error())
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: tidy the head of %s of %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// scopeOrGate posts the scope status when a Scopes is wired, then starts the gate from head.
func (s *Scheduler) scopeOrGate(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head forge.PR) error {
	if s.d.Scopes == nil {
		return s.startGate(ctx, p, run, pr, &head)
	}
	return s.scopeHead(ctx, p, run, task, pr, head)
}
