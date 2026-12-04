package sched

import (
	"context"

	"github.com/polandy/fanin/internal/gate"
)

// readGate reads the gate for the job; the gate was green before, so its advisory wait is used up (GH-23).
func (s *Scheduler) readGate(ctx context.Context, j mergeJob) (gate.Result, error) {
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	if err != nil {
		return gate.Result{}, err
	}
	target.GuardGo = j.goHead != ""
	res, err := gate.Read(ctx, r, target)
	if err == nil && res.Wait == gate.WaitAdvisory {
		target.AdvisoryDone = true
		res, err = gate.Read(ctx, r, target)
	}
	return res, err
}
