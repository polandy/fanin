package owner

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// checkRef refuses an answer bound to a closed or foreign question, or to a revision the task has left.
func (s *Service) checkRef(ctx context.Context, task model.TaskID, ref Ref) error {
	if ref.QuestionID != "" {
		named, err := s.store.Question(ctx, ref.QuestionID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return fmt.Errorf("%w: task %q has no question %q; read its open question again", ErrStaleAnswer, task,
				ref.QuestionID)
		case err != nil:
			return fmt.Errorf("owner: answer task %q: %w", task, err)
		case named.TaskID != task:
			return fmt.Errorf("%w: question %q belongs to task %q, not %q; answer it on its own task",
				ErrStaleAnswer, ref.QuestionID, named.TaskID, task)
		case !named.AnsweredAt.IsZero():
			return fmt.Errorf("%w: question %q of task %q is already closed: %s; read its open question again",
				ErrStaleAnswer, ref.QuestionID, task, named.Answer)
		}
	}
	if ref.Revision == 0 {
		return nil
	}
	t, err := s.store.Task(ctx, task)
	if err != nil {
		return fmt.Errorf("owner: answer task %q: %w", task, err)
	}
	if t.Revision != ref.Revision {
		return fmt.Errorf("%w: task %q is at revision %d, the answer names revision %d; read its open question again",
			ErrStaleAnswer, task, t.Revision, ref.Revision)
	}
	return nil
}
