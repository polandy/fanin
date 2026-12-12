package owner

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// runStuckCommand runs the command that answer d of stuck question q names; a cancel returns the questions it asks.
func runStuckCommand(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, d Delivery, reason string) (
	asked []askedQuestion, err error) {
	if branch, ok := strings.CutPrefix(d.Text, StuckAdoptPrefix); ok {
		return nil, adoptTx(ctx, tx, q.TaskID, branch, reason)
	}
	switch d.Text {
	case StuckClosePR:
		return nil, resumeTx(ctx, tx, q.TaskID, cmp.Or(d.Typed, reason))
	case StuckResume:
		return nil, resumeTx(ctx, tx, q.TaskID, cmp.Or(d.Typed, reason))
	case StuckRelease:
		return nil, releaseTx(ctx, tx, q.TaskID, "", reason)
	case StuckReleaseDependents:
		task, err := tx.Task(ctx, q.TaskID)
		if err != nil {
			return nil, err
		}
		deps, err := dependents(ctx, tx, task)
		if err != nil {
			return nil, err
		}
		for _, dep := range deps {
			if err := releaseTx(ctx, tx, dep.ID, "", reason); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case StuckCancel:
		return cancelTx(ctx, tx, q.TaskID, "", reason, false)
	case StuckRetryGate:
		return nil, retryGateTx(ctx, tx, q.TaskID, reason)
	case StuckMarkDone:
		return nil, markDoneTx(ctx, tx, q.TaskID, reason)
	case StuckShip:
		return nil, resumeAs(ctx, tx, q.TaskID, ShipReason, model.Attrs{model.AttrKind: model.ResumeShip})
	case StuckRequeueCIFix:
		return nil, resumeTx(ctx, tx, q.TaskID, cmp.Or(d.Typed, reason))
	case StuckRedirect:
		if strings.TrimSpace(d.Typed) == "" {
			return nil, fmt.Errorf("%w: %q to stuck question %q needs your text; answer with --text", ErrInvalidAnswer,
				d.Text, q.ID)
		}
		return nil, resumeTx(ctx, tx, q.TaskID, d.Typed)
	case StuckKeepCIHold:
		return nil, nil
	case StuckLiftCIHold:
		h, ok, err := ciHoldOf(ctx, tx, q.TaskID)
		if err != nil || !ok {
			return nil, err
		}
		return nil, tx.LiftHold(ctx, h.ID)
	}
	return nil, fmt.Errorf("%w: %q to stuck question %q; pick one of %s", ErrInvalidAnswer, d.Text, q.ID,
		optionList(q))
}
