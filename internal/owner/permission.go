package owner

import (
	"context"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// closeRunPermissions closes the run's open permission questions once its dialog is answered: the dialog is what
// the permitted call opened (see SCENARIOS OA-31).
func closeRunPermissions(ctx context.Context, tx *store.Tx, answered model.OwnerQuestion) error {
	if answered.Kind != model.QuestionDialog || answered.RunID == "" {
		return nil
	}
	open, err := tx.OpenRunQuestions(ctx, answered.RunID)
	if err != nil {
		return err
	}
	for _, o := range open {
		if o.Kind != model.QuestionPermission {
			continue
		}
		if err := tx.AnswerQuestion(ctx, o.ID, SupersededQuestionAnswer, model.AnsweredByFanin); err != nil {
			return err
		}
	}
	return nil
}
