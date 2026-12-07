package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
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

// goVerify starts fanin's verify of the head a go's re-gate found without one, as the gate turn does; the go stands,
// so a passed verify goes on to the review and the merge (SCENARIOS VF-10).
func (s *Scheduler) goVerify(ctx context.Context, j mergeJob, res gate.Result) error {
	s.goAgain[j.run.TaskID] = true
	task, err := s.d.Store.Task(ctx, j.run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s for its verify: %w", j.run.TaskID, err)
	}
	return s.catchUpThen(ctx, j.p, j.run, task, j.pr, res.Head, model.LeaseVerify, s.verify)
}

// goBackground starts the verify of a head that needs one, else its review, for a go's re-gate.
func (s *Scheduler) goBackground(ctx context.Context, j mergeJob, res gate.Result) error {
	if s.verifiable(j.run.TaskID, res) {
		return s.goVerify(ctx, j, res)
	}
	return s.goReview(ctx, j, res)
}
