package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"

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
	// AutoAnswerLimit is how many questions of one task fanin answers; the next one waits for the owner.
	AutoAnswerLimit = 2
)

// ErrAutoRefused is an auto answer fanin must not give: the question is not a routine one, so it stays open.
var ErrAutoRefused = errors.New("owner: question is not auto-answerable")

// HighImpactLabels mark a task whose questions only the owner answers.
var HighImpactLabels = []string{"release", "high-impact", "secrets", "deletion", "deploy"}

// autoStates are the task states of the routine stuck rows; a failed task has a row of its own.
var autoStates = []model.TaskState{model.TaskPaused, model.TaskNeedsOwner}

// AutoAnswer answers the open question id with its recommended option when the class table (Classify) makes it
// routine and fanin answered fewer than AutoAnswerLimit questions of the task; any other question is
// ErrAutoRefused, stays open and is recorded as auto_refused with its class. Only a stuck question has a command
// fanin runs (see SCENARIOS OA-23..OA-25, AU-2, AU-4).
func (s *Service) AutoAnswer(ctx context.Context, id string) error {
	s.answering.Lock()
	defer s.answering.Unlock()
	q, err := s.store.Question(ctx, id)
	if err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	if !q.AnsweredAt.IsZero() {
		return fmt.Errorf("%w: question %q of task %q is already closed", ErrAutoRefused, id, q.TaskID)
	}
	task, err := s.store.Task(ctx, q.TaskID)
	if err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	// Fail closed: nothing is answered while the project's settings do not read (SCENARIOS AU-25).
	if _, _, err := s.Autonomy(ctx, task.Project); err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	facts, err := s.store.DecisionFacts(ctx, q.TaskID)
	if err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	var guard []string
	if s.guardPaths != nil {
		guard = s.guardPaths(task.Project)
	}
	c := Classify(q, task, ClassProject{GuardPaths: guard})
	if why := autoRefusal(q, c, facts.AutoAnswers); why != "" {
		if err := s.recordRefusal(ctx, q, task.Project, c.Class, why); err != nil {
			return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
		}
		return fmt.Errorf("%w: question %q of task %q %s; the owner answers it", ErrAutoRefused, id, q.TaskID, why)
	}
	if _, err := s.answerStuck(ctx, q, Delivery{Question: q, Mode: DeliverPrompt, Option: q.Recommended + 1,
		Text: recommended(q)}, true, ""); err != nil {
		return err
	}
	return nil
}

// autoRefusal says why fanin must not answer q of class c, whose task has had done auto answers; empty means it may.
func autoRefusal(q model.OwnerQuestion, c Classification, done int) string {
	switch {
	case !c.Routine:
		return fmt.Sprintf("is of the owner-only class %s", c.Class)
	case !slices.Contains(c.Answers, recommended(q)):
		return fmt.Sprintf("is of class %s, which does not pick %q", c.Class, recommended(q))
	case q.Kind != model.QuestionStuck:
		return fmt.Sprintf("is a %s question, for which fanin runs no command", q.Kind)
	case done >= AutoAnswerLimit:
		return fmt.Sprintf("is on a task fanin already answered %d times", done)
	}
	return ""
}

// recordRefusal appends auto_refused for q, naming its class.
func (s *Service) recordRefusal(ctx context.Context, q model.OwnerQuestion, project string, class model.StopClass,
	why string) error {
	return s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoRefused, Project: project, TaskID: q.TaskID,
			RunID: q.RunID, Detail: fmt.Sprintf(AutoRefusedDetail, q.TaskID, q.ID, why),
			Attrs: model.Attrs{model.AttrClass: string(class)}})
		return err
	})
}
