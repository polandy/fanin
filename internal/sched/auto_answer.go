package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// autoAnswerDue answers the open stuck questions of projects with the policy on whose grace period has passed;
// a question fanin must not answer is left open and not offered again (SCENARIOS OA-23, OA-25).
func (s *Scheduler) autoAnswerDue(ctx context.Context) error {
	if s.d.Owner == nil {
		return nil
	}
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return fmt.Errorf("sched: auto answer: read the open questions: %w", err)
	}
	now := s.d.Clock.Now()
	policies := map[string]bool{}
	for _, q := range qs {
		p, ok := s.project(q.Project)
		if !ok {
			continue
		}
		on, err := s.autoPolicy(ctx, p, q, policies)
		if err != nil {
			return fmt.Errorf("sched: auto answer question %s: %w", q.ID, err)
		}
		if !on {
			continue
		}
		if q.Cause != model.StopTransient {
			if err := s.refuseAuto(ctx, p, q); err != nil {
				return err
			}
			continue
		}
		if s.errHeld(p.Name) {
			continue
		}
		if q.AskedAt.Add(p.AutoAnswerGrace.Std()).After(now) {
			continue
		}
		if waits, err := s.waitsOnFix(ctx, q.TaskID); err != nil || waits {
			if err != nil {
				return fmt.Errorf("sched: auto answer question %s: %w", q.ID, err)
			}
			continue
		}
		log := s.logFor(p.Name, q.TaskID, q.RunID)
		switch err := s.answerWithinLimits(ctx, p.Name, q.ID); {
		case errors.Is(err, owner.ErrPolicyAsk):
			// The policy changed after the offer: the question is offered again under autopilot.
			log.InfoContext(ctx, "sched: the policy is ask, question left to the owner", "question", q.ID)
		case errors.Is(err, owner.ErrAutoRefused):
			s.autoRefused[q.ID] = true
			log.InfoContext(ctx, "sched: question left to the owner", "question", q.ID, "err", err)
		case errors.Is(err, owner.ErrUnreadableSetting):
			s.holdProject(ctx, p.Name, log, err)
		case err != nil:
			return fmt.Errorf("sched: auto answer question %s: %w", q.ID, err)
		default:
			log.InfoContext(ctx, "sched: answered a routine question with its recommendation", "question", q.ID)
		}
	}
	return nil
}

// answerWithinLimits offers question to the auto answer with the limits in effect for project.
func (s *Scheduler) answerWithinLimits(ctx context.Context, project, question string) error {
	a, _, err := s.d.Owner.Autonomy(ctx, project)
	if err != nil {
		return err
	}
	return s.d.Owner.AutoAnswer(ctx, question, a.Limits)
}

// autoPolicy reports whether fanin may answer q, a stuck question not yet refused, of project p; policies keeps what
// this pass read. An unreadable setting answers nothing and holds the project for the retry delay (SCENARIOS AU-25).
func (s *Scheduler) autoPolicy(ctx context.Context, p config.Project, q model.OwnerQuestion,
	policies map[string]bool) (bool, error) {
	if q.Kind != model.QuestionStuck || s.autoRefused[q.ID] {
		return false, nil
	}
	if on, read := policies[p.Name]; read {
		return on, nil
	}
	unclaimedAsk := p.AutoAnswer != nil && p.AutoAnswer.Value != true
	policy, err := s.d.Owner.PolicyInEffect(ctx, p.Name, unclaimedAsk)
	switch {
	case errors.Is(err, owner.ErrUnreadableSetting):
		s.holdUnreadable(ctx, p.Name, s.logFor(p.Name, q.TaskID, q.RunID), err)
	case err != nil:
		return false, fmt.Errorf("read the policy of %s: %w", p.Name, err)
	}
	on := err == nil && policy == owner.PolicyAutopilot
	policies[p.Name] = on
	return on, nil
}

// holdUnreadable logs an unreadable policy and holds project. A held project keeps its retry: holding it again
// would push it back on every pass.
func (s *Scheduler) holdUnreadable(ctx context.Context, project string, log *slog.Logger, err error) {
	if !s.errHeld(project) {
		s.holdProject(ctx, project, log, err)
		return
	}
	log.ErrorContext(ctx, "sched: the autonomy policy does not read", "project", project, "err", err)
}

// refuseAuto leaves the stuck question q, whose cause no retry can clear, to the owner and records auto_refused
// once, also across restarts (SCENARIOS OA-25).
func (s *Scheduler) refuseAuto(ctx context.Context, p config.Project, q model.OwnerQuestion) error {
	task, err := s.d.Store.Task(ctx, q.TaskID)
	if err != nil {
		return fmt.Errorf("sched: record auto_refused for question %s: %w", q.ID, err)
	}
	done, err := owner.Refused(ctx, s.d.Store, q.TaskID, q.ID)
	if err != nil {
		return fmt.Errorf("sched: record auto_refused for question %s: %w", q.ID, err)
	}
	if done {
		s.autoRefused[q.ID] = true
		return nil
	}
	// A stuck question names no paths, so no guard path can change its class.
	class := owner.Classify(q, task, owner.ClassProject{}).Class
	detail := fmt.Sprintf(owner.AutoRefusedDetail, q.TaskID, q.ID, "has a cause a retry cannot clear")
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoRefused, Project: p.Name, TaskID: q.TaskID,
			RunID: q.RunID, Detail: detail,
			Attrs: model.Attrs{model.AttrClass: string(class), model.AttrQuestion: q.ID}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record auto_refused for question %s: %w", q.ID, err)
	}
	s.autoRefused[q.ID] = true
	s.logFor(p.Name, q.TaskID, q.RunID).InfoContext(ctx, "sched: question left to the owner", "question", q.ID)
	return nil
}

// waitsOnFix reports whether task id waits on a hold or a fix: its question is answered by the lift, not by fanin
// (SCENARIOS OA-50).
func (s *Scheduler) waitsOnFix(ctx context.Context, id model.TaskID) (bool, error) {
	waits, err := s.d.Store.TaskSuspectWaits(ctx, id)
	if err != nil {
		return false, fmt.Errorf("read the suspect waits of %s: %w", id, err)
	}
	return len(waits) > 0, nil
}

// nextAutoAnswer returns the earliest grace-period end of an open question fanin may answer, or the zero time.
func (s *Scheduler) nextAutoAnswer(ctx context.Context) (time.Time, error) {
	if s.d.Owner == nil {
		return time.Time{}, nil
	}
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("sched: auto answer: read the open questions: %w", err)
	}
	var next time.Time
	policies := map[string]bool{}
	for _, q := range qs {
		p, ok := s.project(q.Project)
		if !ok || q.Cause != model.StopTransient || s.errHeld(p.Name) {
			continue
		}
		on, err := s.autoPolicy(ctx, p, q, policies)
		if err != nil {
			return time.Time{}, fmt.Errorf("sched: auto answer question %s: %w", q.ID, err)
		}
		if !on {
			continue
		}
		if waits, err := s.waitsOnFix(ctx, q.TaskID); err != nil || waits {
			if err != nil {
				return time.Time{}, fmt.Errorf("sched: auto answer question %s: %w", q.ID, err)
			}
			continue
		}
		if at := q.AskedAt.Add(p.AutoAnswerGrace.Std()); next.IsZero() || at.Before(next) {
			next = at
		}
	}
	return next, nil
}
