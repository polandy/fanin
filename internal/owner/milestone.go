package owner

import (
	"context"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// MilestoneAnswerer runs the owner's answer to a milestone question (SCENARIOS MS-3, MS-7); internal/milestone is it.
type MilestoneAnswerer interface {
	AnswerMilestone(ctx context.Context, q model.OwnerQuestion, d Delivery) (note string, err error)
}

// SetMilestones sets the answerer of milestone questions; call it before serving.
func (s *Service) SetMilestones(m MilestoneAnswerer) { s.milestones = m }

// Pending are the questions a caller's transaction asked; Notify sends their notes after the commit.
type Pending struct{ asked []askedQuestion }

// Add appends the questions of o to p.
func (p *Pending) Add(o Pending) { p.asked = append(p.asked, o.asked...) }

// CancelTx cancels task id with reason inside tx, as Cancel does without a replacement (SCENARIOS MS-10).
func CancelTx(ctx context.Context, tx *store.Tx, id model.TaskID, reason string) (Pending, error) {
	asked, err := cancelTx(ctx, tx, id, "", reason, false)
	return Pending{asked: asked}, err
}

// AskTx stores q and moves its task to needs_owner inside tx, as Ask does (SCENARIOS MS-3, MS-7).
func AskTx(ctx context.Context, tx *store.Tx, q model.OwnerQuestion) (Pending, error) {
	id, project, err := ask(ctx, tx, q)
	if err != nil {
		return Pending{}, err
	}
	return Pending{asked: []askedQuestion{{project: project, id: id, q: q}}}, nil
}

// Notify sends the notes of the questions in p; call it after the transaction committed.
func (s *Service) Notify(ctx context.Context, p Pending) { s.notifyAll(ctx, p.asked) }
