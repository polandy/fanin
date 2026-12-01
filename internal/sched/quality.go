package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// noteQuality records a final gate answer in the task's quality record: the first review verdict and each red CI
// run (SCENARIOS OB-10).
func (s *Scheduler) noteQuality(ctx context.Context, id model.TaskID, res gate.Result) error {
	has := func(c gate.Cause) bool {
		return res.Verdict == gate.Red && (res.Cause == c || slices.Contains(res.Also, c))
	}
	var review model.ReviewVerdict
	switch {
	case res.Verdict.IsGreen():
		review = model.ReviewReady
	case has(gate.CauseReview):
		review = model.ReviewNotReady
	}
	redCI := has(gate.CauseCI)
	if review == "" && !redCI {
		return nil
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if review != "" {
			if err := tx.NoteFirstReview(ctx, id, review); err != nil {
				return err
			}
		}
		if redCI {
			return tx.CountRedCI(ctx, id)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("sched: record the gate answer of task %s: %w", id, err)
	}
	return nil
}
