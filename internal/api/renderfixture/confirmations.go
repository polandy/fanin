package renderfixture

import (
	"context"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Confirmations lists the fixture's confirmations with status; a pending one past its expiry counts as expired.
func (s *source) Confirmations(_ context.Context, status model.ConfirmStatus) ([]model.Confirmation, error) {
	now := s.f.clock.Now()
	var out []model.Confirmation
	for _, c := range s.f.Confirmations {
		st := c.Status
		if st == model.ConfirmPending && !now.Before(c.ExpiresAt) {
			st = model.ConfirmExpired
		}
		if st == status {
			c.Status = st
			out = append(out, c)
		}
	}
	return out, nil
}

// ShownConfirmations applies the rule and order of store.ShownConfirmations to the fixture's list.
func (s *source) ShownConfirmations(_ context.Context, now time.Time) ([]model.Confirmation, error) {
	var pending, expired []model.Confirmation
	for i, c := range s.f.Confirmations {
		if c.Status != model.ConfirmPending && c.Status != model.ConfirmExpired {
			continue
		}
		if c.Status == model.ConfirmPending && c.ExpiresAt.After(now) {
			pending = append(pending, c)
			continue
		}
		asked := slices.ContainsFunc(s.f.Confirmations[i+1:], func(n model.Confirmation) bool {
			return n.Action == c.Action && n.Task == c.Task
		})
		old := !c.ExpiresAt.After(now.Add(-model.ConfirmationShown))
		if asked || old || c.ExpiresAt.After(now) || !c.DismissedAt.IsZero() {
			continue
		}
		c.Status = model.ConfirmExpired
		expired = append(expired, c)
	}
	slices.SortStableFunc(pending, func(a, b model.Confirmation) int { return a.ExpiresAt.Compare(b.ExpiresAt) })
	slices.SortStableFunc(expired, func(a, b model.Confirmation) int { return b.ExpiresAt.Compare(a.ExpiresAt) })
	return append(pending, expired...), nil
}
