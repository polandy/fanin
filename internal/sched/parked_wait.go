package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// parkedWait is the sentence that names what the parked task t waits for: a ci hold, a predecessor, its PR, else
// the owner (SCENARIOS CH-106).
func (s *Admission) parkedWait(ctx context.Context, p config.Project, t model.Task) (string, error) {
	keys, err := s.d.Store.TaskSuspectWaits(ctx, t.ID)
	if err != nil {
		return "", fmt.Errorf("sched: read what %s waits on: %w", t.ID, err)
	}
	preds := slices.Clone(t.After)
	for _, key := range keys {
		if strings.HasPrefix(key, model.HoldCheckKey) {
			holds, err := s.d.Store.Holds(ctx, t.Project)
			if err != nil {
				return "", fmt.Errorf("sched: read the holds of %s: %w", t.Project, err)
			}
			if i := slices.IndexFunc(holds, func(h model.Hold) bool {
				return h.Kind == model.HoldCI && h.FixTask != t.ID
			}); i >= 0 {
				return fmt.Sprintf("It waits for ci hold %s (%s).", holds[i].ID, holds[i].Reason), nil
			}
			continue
		}
		var suspects []model.SuspectTest
		if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			suspects, err = tx.SuspectTests(ctx, t.Project, key)
			return err
		}); err != nil {
			return "", fmt.Errorf("sched: read the suspect test %s of %s: %w", key, t.ID, err)
		}
		for _, x := range suspects {
			if x.FixTask != "" && x.FixTask != t.ID {
				preds = append(preds, x.FixTask)
			}
		}
	}
	for _, id := range preds {
		pred, err := model.ResolveAfter(id, func(id model.TaskID) (model.Task, error) { return s.d.Store.TaskRef(ctx, id) })
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Sprintf("It waits for predecessor %s (unknown).", id), nil
		}
		if err != nil {
			return "", fmt.Errorf("sched: read predecessor %s of %s: %w", id, t.ID, err)
		}
		if pred.State != model.TaskDone {
			return fmt.Sprintf("It waits for predecessor %s (%s).", pred.ID, pred.Title), nil
		}
	}
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return "", err
	}
	if i := slices.IndexFunc(open, func(o model.OpenPR) bool { return o.Task == t.ID }); i >= 0 {
		return fmt.Sprintf("It waits on you for PR %s (%s).", open[i].Label(), t.Title), nil
	}
	return "It waits for you to unpark it.", nil
}
