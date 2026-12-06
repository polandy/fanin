package owner

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Texts of the mockup answers (see SCENARIOS MG-13).
const (
	// MockupApprovedReason is the reason of the gate_retry an approval appends; the gate reads the PR again and merges.
	MockupApprovedReason = "mockup approved"
	// MockupRejectedReason is the cancel reason of a rejected mockup.
	MockupRejectedReason = "mockup rejected by the owner"
)

// answerMockup records the approve or reject answer d to mockup question q and runs its command in one transaction:
// approve gates the PR again, reject cancels the task.
func (s *Service) answerMockup(ctx context.Context, q model.OwnerQuestion, d Delivery) (note string, err error) {
	var asked []askedQuestion
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		asked = nil
		if err := tx.AnswerQuestion(ctx, q.ID, d.Recorded(), model.AnsweredByOwner); err != nil {
			return err
		}
		if d.Text == MockupApprove {
			return retryGateTx(ctx, tx, q.TaskID, MockupApprovedReason)
		}
		asked, err = cancelTx(ctx, tx, q.TaskID, "", MockupRejectedReason, false)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("owner: answer mockup question %q of task %q: %w", q.ID, q.TaskID, err)
	}
	s.notifyAll(ctx, asked)
	return "", nil
}

// Prompt is the text the worker gets for a prompt delivery: the owner's text when there is one, else the label.
func (d Delivery) Prompt() string {
	if d.Typed != "" {
		return d.Typed
	}
	return d.Text
}
