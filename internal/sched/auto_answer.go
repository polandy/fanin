package sched

import (
	"context"
	"errors"
	"fmt"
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
	for _, q := range qs {
		p, ok := s.project(q.Project)
		if ok && s.autoPolicy(p, q) && q.Cause != model.StopTransient {
			if err := s.refuseAuto(ctx, p, q); err != nil {
				return err
			}
			continue
		}
		if !ok || !s.autoCandidate(p, q) || s.errHeld(p.Name) {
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

// autoCandidate reports whether fanin may consider answering q of project p after its grace period.
func (s *Scheduler) autoCandidate(p config.Project, q model.OwnerQuestion) bool {
	return s.autoPolicy(p, q) && q.Cause == model.StopTransient
}

// autoPolicy reports whether the auto answer is on for q, a stuck question not yet refused.
func (s *Scheduler) autoPolicy(p config.Project, q model.OwnerQuestion) bool {
	return p.AutoAnswer && q.Kind == model.QuestionStuck && !s.autoRefused[q.ID]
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
	for _, q := range qs {
		p, ok := s.project(q.Project)
		if !ok || !s.autoCandidate(p, q) || s.errHeld(p.Name) {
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
