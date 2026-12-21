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
	if task.State != model.TaskQueued {
		return fmt.Errorf("%w: task %q is %s after this command; a note goes to the next run, so use it on an answer or resume that queues the task",
			ErrNoNextRun, id, task.State)
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerNote, Project: task.Project, TaskID: id, Detail: note})
	return err
}

// ResumeTaskNote is ResumeTask that also hands note, if set, to the task's next run (SCENARIOS OA-100).
func (s *Service) ResumeTaskNote(ctx context.Context, id model.TaskID, reason string, note *string) error {
	n, err := cleanNote(note)
	if err != nil {
		return err
	}
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := resumeTx(ctx, tx, id, reason); err != nil {
			return err
		}
		if note != nil {
			if err := appendNote(ctx, tx, id, n); err != nil {
				return err
			}
		}
		return interveneTask(ctx, tx, id, model.InterventionTaskResume)
	}); err != nil {
		return fmt.Errorf("owner: resume task %q: %w", id, err)
	}
	return nil
}
