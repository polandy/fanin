package owner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// answeredQuestion picks the question an answer is for: the named open one, else the task's only open one. Several
// open questions without a name are ErrAmbiguousAnswer (see SCENARIOS OA-53). A question that replaced another one
// takes an answer without a name only with text (WD-40).
func (s *Service) answeredQuestion(ctx context.Context, task model.TaskID, text string, ref Ref) (model.OwnerQuestion, error) {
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
		if strings.TrimSpace(text) != "" {
			return open[0], nil // a text runs no command but redirect
		}
		return open[0], s.refuseReplaced(ctx, open[0])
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

// refuseReplaced is ErrStaleAnswer when stuck question q was asked as its run ended, in place of a question of that
// run: a bare number may have been read from the old one, and here it would run a command (SCENARIOS WD-40).
func (s *Service) refuseReplaced(ctx context.Context, q model.OwnerQuestion) error {
	if q.Kind != model.QuestionStuck || q.RunID == "" {
		return nil
	}
	qs, err := s.store.TaskQuestions(ctx, q.TaskID)
	if err != nil {
		return fmt.Errorf("owner: answer task %q: %w", q.TaskID, err)
	}
	if !slices.ContainsFunc(qs, func(old model.OwnerQuestion) bool {
		return old.RunID == q.RunID && old.AnsweredAt.Equal(q.AskedAt) && strings.HasPrefix(old.Answer, store.RunEndedAnswer)
	}) {
		return nil
	}
	return fmt.Errorf("%w: the question of task %q changed as its run ended; the open one takes %s: "+
		"answer with --text TEXT, or name it with --question %s", ErrStaleAnswer, q.TaskID, optionList(q), q.ID)
}
