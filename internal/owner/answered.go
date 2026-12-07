package owner

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// answeredQuestion picks the question an answer is for: the named open one, else the task's only open one. Several
// open questions without a name are ErrAmbiguousAnswer (see SCENARIOS OA-53).
func (s *Service) answeredQuestion(ctx context.Context, task model.TaskID, ref Ref) (model.OwnerQuestion, error) {
	open, err := s.store.OpenTaskQuestions(ctx, task)
	if err != nil {
		return model.OwnerQuestion{}, fmt.Errorf("owner: answer task %q: %w", task, err)
	}
	if ref.QuestionID != "" {
		for _, q := range open {
			if q.ID == ref.QuestionID {
				return q, nil
			}
		}
		return model.OwnerQuestion{}, fmt.Errorf("%w: question %q of task %q is no longer open; read its open questions again",
			ErrStaleAnswer, ref.QuestionID, task)
	}
	switch len(open) {
	case 0:
		return s.store.OpenTaskQuestion(ctx, task)
	case 1:
		return open[0], nil
	}
	var b strings.Builder
	for _, q := range open {
		fmt.Fprintf(&b, "\n  %s (%s):", q.ID, q.Kind)
		for i, o := range q.Options {
			fmt.Fprintf(&b, " %d) %s", i+1, o.Label)
		}
	}
	return model.OwnerQuestion{}, fmt.Errorf("%w: task %q has %d open questions; name one with --question ID:%s",
		ErrAmbiguousAnswer, task, len(open), b.String())
}
