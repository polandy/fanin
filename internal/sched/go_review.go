package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/gate"
)

// goReview starts fanin's review of the head a go's re-gate found without one, as the gate turn does; the go stands,
// so a ready review merges (SCENARIOS OC-41).
func (s *Scheduler) goReview(ctx context.Context, j mergeJob, res gate.Result) error {
	s.goAgain[j.run.TaskID] = true
	s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, GoReviews, "pr", j.ref(), "head", res.Head)
	task, err := s.d.Store.Task(ctx, j.run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s for its review: %w", j.run.TaskID, err)
	}
	return s.catchUpThenReview(ctx, j.p, j.run, task, j.pr, res.Head)
}
