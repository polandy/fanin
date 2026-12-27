package renderfixture

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ConfirmationByID finds a confirmation of the fixture.
func (s *source) ConfirmationByID(_ context.Context, id string) (model.Confirmation, error) {
	for _, c := range s.f.Confirmations {
		if c.ID == id {
			return c, nil
		}
	}
	return model.Confirmation{}, fmt.Errorf("%w: confirmation %q is not in the fixture", store.ErrNotFound, id)
}

// OwnerActEvents is the fixture's events of types by an owner actor below before, newest first.
func (s *source) OwnerActEvents(_ context.Context, types []model.EventType, before int64, limit int) ([]model.Event,
	error) {
	var out []model.Event
	for _, e := range slices.Backward(s.f.Events) {
		if len(out) < limit && (before == 0 || e.Seq < before) && slices.Contains(types, e.Type) &&
			e.Actor != "" && e.Actor != model.ActorQueue && e.Actor != model.ActorFanind {
			out = append(out, e)
		}
	}
	return out, nil
}
