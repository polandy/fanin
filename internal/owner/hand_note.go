package owner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

var (
	// ErrEmptyNote is a --note that is empty or blank.
	ErrEmptyNote = errors.New("owner: the note is empty")
	// ErrNoNextRun is a note for a task that no run follows after the command.
	ErrNoNextRun = errors.New("owner: no next run")
)

// ResumeWithoutNote is the note of the next run when the owner resumes a blocked task without one (SCENARIOS OA-104).
const ResumeWithoutNote = "The owner resumed this task without a note: take the option your blocked report recommended " +
	"and record it as your decision; do not ask the same question again."

// noteForBlocked is ResumeWithoutNote if task id's latest run reported blocked and it is no plan task, else "".
// Call it before the resume cancels that run.
func noteForBlocked(ctx context.Context, tx *store.Tx, id model.TaskID) (string, error) {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return "", err
	}
	if task.Shape == model.ShapePlan {
		return "", nil
	}
	run, err := tx.LatestRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if run.Result == nil || run.Result.Kind != model.ResultBlocked {
		return "", nil
	}
	return ResumeWithoutNote, nil
}

// cleanNote is the trimmed note, or ErrEmptyNote for a given but blank one; nil is no note.
func cleanNote(note *string) (string, error) {
	if note == nil {
		return "", nil
	}
	n := strings.TrimSpace(*note)
	if n == "" {
		return "", fmt.Errorf("%w; give the text for the next run or leave --note out", ErrEmptyNote)
	}
	return n, nil
}

// appendNote stores note as an owner_note of task id inside tx; it needs the task queued for a next run. An empty
// note is no note.
func appendNote(ctx context.Context, tx *store.Tx, id model.TaskID, note string) error {
	if note == "" {
		return nil
	}
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if task.Shape == model.ShapePlan {
		return fmt.Errorf("%w: task %q is a plan task and its planner takes no note; give plan feedback in the answer text", ErrNoNextRun, id)
	}
	if task.State != model.TaskQueued {
		return fmt.Errorf("%w: task %q is %s after this command; a note goes to the next run, so use it on an answer or resume that queues the task",
			ErrNoNextRun, id, task.State)
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerNote, Project: task.Project, TaskID: id, Detail: note})
	return err
}

// ResumeTaskNote is ResumeTask that also hands note to the task's next run; without one a blocked task gets
// ResumeWithoutNote (SCENARIOS OA-100, OA-104).
func (s *Service) ResumeTaskNote(ctx context.Context, id model.TaskID, reason string, note *string) error {
	n, err := cleanNote(note)
	if err != nil {
		return err
	}
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		hand := n
		if note == nil {
			var err error
			if hand, err = noteForBlocked(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := resumeTx(ctx, tx, id, reason); err != nil {
			return err
		}
		if err := appendNote(ctx, tx, id, hand); err != nil {
			return err
		}
		return interveneTask(ctx, tx, id, model.InterventionTaskResume)
	}); err != nil {
		return fmt.Errorf("owner: resume task %q: %w", id, err)
	}
	return nil
}

// recordAnswer records answer d of q in tx, widens the scope on its request and queues the task once no question is
// open; a note then goes to its next run, and a note with questions left open is refused.
func (s *Service) recordAnswer(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, d Delivery, rev int64, hand string) error {
	task := q.TaskID
	if err := tx.AnswerQuestion(ctx, q.ID, d.Recorded(), model.AnsweredByOwner); err != nil {
		return err
	}
	if q.Kind == model.QuestionScope && d.Text == model.ScopeWiden {
		var err error
		if rev, err = s.widenAt(ctx, tx, task, q, rev); err != nil {
			return err
		}
	}
	open, err := tx.OpenTaskQuestions(ctx, task)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		if hand != "" {
			return fmt.Errorf("%w: task %q has %d more open questions; answer them first", ErrNoNextRun, task, len(open))
		}
		return nil
	}
	err = resumeTaskAt(ctx, tx, q, rev)
	if err == nil && hand != "" {
		err = appendNote(ctx, tx, task, hand)
	}
	if errors.Is(err, store.ErrStaleRevision) {
		if hand != "" {
			return fmt.Errorf("%w: task %q moved on during the answer; the note was not stored, try again", ErrNoNextRun, task)
		}
		s.log.WarnContext(ctx, "owner: task moved on during the answer; left as it is", "task_id", task,
			"run_id", q.RunID, "project", q.Project, "err", err)
		return nil
	}
	return err
}

// ownKind reports whether answerKind handles answer d of q itself rather than the generic path.
func (s *Service) ownKind(q model.OwnerQuestion, d Delivery) bool {
	switch q.Kind {
	case model.QuestionParked, model.QuestionMilestone:
		return true
	case model.QuestionGated:
		return d.Text == model.GatedGo || d.Text == model.GatedSendBack
	case model.QuestionMockup:
		return d.Text == MockupApprove || d.Text == MockupReject
	}
	return false
}

// closeStale closes the stale stuck question q of task with a note and runs no command; an auto answer or a note for
// the next run is refused instead, nothing recorded.
func closeStale(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, task model.Task, auto bool, hand string) (string, error) {
	if hand != "" {
		return "", fmt.Errorf("%w: task %q is %s, not stuck any more; the note was not stored", ErrNoNextRun, task.ID, task.State)
	}
	note := fmt.Sprintf("%s%s is %s", StaleAnswer, task.ID, task.State)
	if err := tx.AnswerQuestion(ctx, q.ID, note, model.AnsweredByFanin); err != nil {
		return "", err
	}
	if auto {
		return note, fmt.Errorf("%w: question %q of task %q is stale: %s", ErrAutoRefused, q.ID, q.TaskID, note)
	}
	return note, nil
}

// runStuckCommandNote is runStuckCommand followed by the note for the next run, if any: the owner's, or
// ResumeWithoutNote for their plain resume of a blocked task. auto marks fanind's own answer, which adds none.
func runStuckCommandNote(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, d Delivery, reason, hand string,
	auto bool) ([]askedQuestion, error) {
	if !auto && d.Text == StuckResume && hand == "" && strings.TrimSpace(d.Typed) == "" {
		var err error
		if hand, err = noteForBlocked(ctx, tx, q.TaskID); err != nil {
			return nil, err
		}
	}
	asked, err := runStuckCommand(ctx, tx, q, d, reason)
	if err != nil {
		return nil, err
	}
	return asked, appendNote(ctx, tx, q.TaskID, hand)
}
