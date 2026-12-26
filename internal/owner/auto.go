package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Texts and limits of the auto answer (see SCENARIOS OA-23..OA-25).
const (
	// AutoAnswerDetail is the auto_answered detail: the task and the option fanin picked.
	AutoAnswerDetail = "auto-answered %s: %s"
	// AutoRefusedDetail is the auto_refused detail: the task, the question and why fanin left it.
	AutoRefusedDetail = "auto-refused %s: question %s %s"
	// AutoAnswerReason is the reason the command of an auto answer records, with the question ID.
	AutoAnswerReason = "fanin answered question "
	// limitWhy ends the auto_refused detail of a limit that was hit.
	limitWhy = "hit the limit %s"
)

// ErrAutoRefused is an auto answer fanin must not give: the question is not a routine one, so it stays open.
var ErrAutoRefused = errors.New("owner: question is not auto-answerable")

// ErrPolicyAsk is the refusal under the policy ask: fanin records nothing for it.
var ErrPolicyAsk = fmt.Errorf("%w: policy %s", ErrAutoRefused, PolicyAsk)

// HighImpactLabels mark a task whose questions only the owner answers.
var HighImpactLabels = []string{"release", "high-impact", "secrets", "deletion", "deploy"}

// AutoKinds are the question kinds fanin runs a command for.
var AutoKinds = []model.QuestionKind{model.QuestionStuck, model.QuestionBlocker, model.QuestionParked}

// autoStates are the task states of the routine stuck rows; a failed task has a row of its own.
var autoStates = []model.TaskState{model.TaskPaused, model.TaskNeedsOwner}

// AutoAnswer answers the open question id with its recommended option when the class table (Classify) makes it
// routine and no limit on self-help is hit, the task's limits being l; any other question is ErrAutoRefused, stays
// open and is recorded once as auto_refused with its class. Only stuck, blocker and parked questions have a command
// fanin runs (see SCENARIOS OA-23..OA-25, AU-2 to AU-4, AU-7 to AU-10). sharedPaths are the project's
// scope_shared_paths.
// Under the stored policy ask it is ErrPolicyAsk and writes nothing (AU-5).
func (s *Service) AutoAnswer(ctx context.Context, id string, l Limits, sharedPaths ...string) error {
	s.answering.Lock()
	defer s.answering.Unlock()
	q, err := s.store.Question(ctx, id)
	if err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	task, err := s.store.Task(ctx, q.TaskID)
	if err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	// Fail closed: nothing is answered while the project's settings do not read (SCENARIOS AU-25).
	settings, _, err := s.Autonomy(ctx, task.Project)
	if err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	if settings.Policy == PolicyAsk {
		return fmt.Errorf("%w: question %q of task %q", ErrPolicyAsk, id, q.TaskID)
	}
	if !q.AnsweredAt.IsZero() {
		return fmt.Errorf("%w: question %q of task %q is already closed", ErrAutoRefused, id, q.TaskID)
	}
	var guard []string
	if s.guardPaths != nil {
		guard = s.guardPaths(task.Project)
	}
	c := Classify(q, task, ClassProject{GuardPaths: guard, SharedPaths: sharedPaths})
	why, hit, err := s.refusalOf(ctx, q, task, c, l)
	if err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	if why != "" {
		if err := s.recordRefusal(ctx, q, task.Project, c.Class, why, hit); err != nil {
			return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
		}
		return fmt.Errorf("%w: question %q of task %q %s; the owner answers it", ErrAutoRefused, id, q.TaskID, why)
	}
	// A stuck question names no run; the answer is about the task's latest one.
	if q.RunID == "" {
		runs, err := s.store.Runs(ctx, q.TaskID)
		if err != nil {
			return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
		}
		if len(runs) > 0 {
			q.RunID = runs[len(runs)-1].ID
		}
	}
	return s.applyAuto(ctx, q, Delivery{Question: q, Mode: DeliverPrompt, Option: q.Recommended + 1,
		Text: recommended(q)})
}

// refusalOf says why fanin leaves q of task to the owner, with the limit it hit, if one; an empty why means it may
// answer.
func (s *Service) refusalOf(ctx context.Context, q model.OwnerQuestion, task model.Task, c Classification,
	l Limits) (string, limitRefusal, error) {
	why := autoRefusal(q, c)
	if why == "" {
		var err error
		if why, err = s.stateRefusal(ctx, q, task); err != nil {
			return "", limitRefusal{}, err
		}
	}
	if why != "" {
		return why, limitRefusal{}, nil
	}
	done, err := countSelfHelp(ctx, s.store, q.TaskID, c.Class, q.Cause)
	if err != nil {
		return "", limitRefusal{}, err
	}
	hit := limitHit(l, done, c.Class, q.Cause, recommended(q))
	if hit.limit == "" && q.Kind == model.QuestionBlocker {
		if hit, err = s.blockerLimit(ctx, q); err != nil {
			return "", limitRefusal{}, err
		}
	}
	if hit.limit != "" {
		why = fmt.Sprintf(limitWhy, hit.limit)
	}
	return why, hit, nil
}

// stateRefusal says why the state of task keeps fanin from answering q; empty means it does not.
func (s *Service) stateRefusal(ctx context.Context, q model.OwnerQuestion, task model.Task) (string, error) {
	switch q.Kind {
	case model.QuestionBlocker:
		return s.unqueueable(ctx, task)
	case model.QuestionParked:
		qs, err := s.store.TaskQuestions(ctx, task.ID)
		if err != nil {
			return "", fmt.Errorf("owner: read the questions of %s: %w", task.ID, err)
		}
		return parkedRefusal(ctx, s.store, task, qs, q.ID)
	}
	return "", nil
}

// applyAuto runs the command of fanin's answer d to q by the question's kind.
func (s *Service) applyAuto(ctx context.Context, q model.OwnerQuestion, d Delivery) error {
	var err error
	switch q.Kind {
	case model.QuestionBlocker:
		err = s.answerBlocker(ctx, q, d, AutoAnswerReason+q.ID)
	case model.QuestionParked:
		_, err = s.answerParked(ctx, q, d, model.AnsweredByFanin, AutoAnswerReason+q.ID)
	default:
		_, err = s.answerStuck(ctx, q, d, true, "")
	}
	return err
}

// autoRefusal says why fanin must not answer q of class c, whatever it did before; empty means it may.
func autoRefusal(q model.OwnerQuestion, c Classification) string {
	switch {
	case !c.Routine:
		return fmt.Sprintf("is of the owner-only class %s", c.Class)
	case !slices.Contains(c.Answers, recommended(q)):
		return fmt.Sprintf("is of class %s, which does not pick %q", c.Class, recommended(q))
	case !slices.Contains(AutoKinds, q.Kind):
		return fmt.Sprintf("is a %s question, for which fanin runs no command", q.Kind)
	case strings.Contains(q.Question, DirtyTreeMarker):
		return "is about uncommitted work in a worktree, which only the owner can commit or discard"
	}
	return ""
}

// recordRefusal appends auto_refused for q unless it has one; a limit that was hit is added to the question's text
// and noted.
func (s *Service) recordRefusal(ctx context.Context, q model.OwnerQuestion, project string, class model.StopClass,
	why string, hit limitRefusal) error {
	if done, err := Refused(ctx, s.store, q.TaskID, q.ID); err != nil || done {
		return err
	}
	attrs := model.Attrs{model.AttrClass: string(class), model.AttrQuestion: q.ID}
	if hit.limit != "" {
		attrs[model.AttrLimit] = string(hit.limit)
		q.Question = fmt.Sprintf(limitedQuestion, q.Question, hit.text)
	}
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if hit.limit != "" {
			if err := tx.SetQuestionText(ctx, q.ID, q.Question); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoRefused, Project: project, TaskID: q.TaskID,
			RunID: q.RunID, Detail: fmt.Sprintf(AutoRefusedDetail, q.TaskID, q.ID, why), Attrs: attrs})
		return err
	})
	if err != nil {
		return err
	}
	if hit.limit != "" && s.notifier != nil {
		s.pushNote(ctx, project, q.ID, q, s.notifier.NotifyLimit)
	}
	return nil
}
