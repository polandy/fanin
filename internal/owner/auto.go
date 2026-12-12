package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// Texts and limits of the auto answer (see SCENARIOS OA-23..OA-25).
const (
	// AutoAnswerDetail is the auto_answered detail: the task and the option fanin picked.
	AutoAnswerDetail = "auto-answered %s: %s"
	// AutoAnswerReason is the reason the command of an auto answer records, with the question ID.
	AutoAnswerReason = "fanin answered question "
	// AutoAnswerLimit is how many questions of one task fanin answers; the next one waits for the owner.
	AutoAnswerLimit = 2
)

// ErrAutoRefused is an auto answer fanin must not give: the question is not a routine one, so it stays open.
var ErrAutoRefused = errors.New("owner: question is not auto-answerable")

// autoOptions are the recommended options fanin may pick on its own; every other option (cancel, release, mark
// done, lifting a ci hold) is the owner's.
var autoOptions = []string{StuckResume, StuckRetryGate}

// HighImpactLabels mark a task whose questions only the owner answers.
var HighImpactLabels = []string{"release", "high-impact", "secrets", "deletion", "deploy"}

// autoStates are the task states whose stuck question fanin may answer: a failed task has a cause to read first.
var autoStates = []model.TaskState{model.TaskPaused, model.TaskNeedsOwner}

// AutoAnswer answers the open stuck question id with its recommended option when that option is routine (resume,
// retry gate), the task is no high-impact one and fanin answered fewer than AutoAnswerLimit questions of it; any
// other question is ErrAutoRefused and stays open (see SCENARIOS OA-23..OA-25).
func (s *Service) AutoAnswer(ctx context.Context, id string) error {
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
	evs, err := s.store.Events(ctx, q.TaskID)
	if err != nil {
		return fmt.Errorf("owner: auto-answer question %q: %w", id, err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventAutoAnswered {
			n++
		}
	}
	if why := autoRefusal(q, task, n); why != "" {
		return fmt.Errorf("%w: question %q of task %q %s; the owner answers it", ErrAutoRefused, id, q.TaskID, why)
	}
	label := q.Options[q.Recommended].Label
	if _, err := s.answerStuck(ctx, q, Delivery{Question: q, Mode: DeliverPrompt, Option: q.Recommended + 1, Text: label},
		true); err != nil {
		return err
	}
	return nil
}

// autoRefusal says why fanin must not answer q of task, which has had done auto answers; empty means it may.
func autoRefusal(q model.OwnerQuestion, task model.Task, done int) string {
	switch {
	case !q.AnsweredAt.IsZero():
		return "is already closed"
	case q.Kind != model.QuestionStuck:
		return fmt.Sprintf("is a %s question", q.Kind)
	case !q.Retryable:
		return "has a cause a retry cannot clear"
	case !slices.Contains(autoOptions, q.Options[q.Recommended].Label):
		return fmt.Sprintf("recommends %q", q.Options[q.Recommended].Label)
	case !slices.Contains(autoStates, task.State):
		return fmt.Sprintf("is on a %s task", task.State)
	case task.Priority == model.PriorityHigh:
		return "is on a high-priority task"
	case slices.ContainsFunc(task.Labels, func(l string) bool { return slices.Contains(HighImpactLabels, l) }):
		return "is on a high-impact task"
	case done >= AutoAnswerLimit:
		return fmt.Sprintf("is on a task fanin already answered %d times", done)
	}
	return ""
}
