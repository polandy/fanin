package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// handOverAs is handOver; a diagnosis run starts on the upgrade model and records its single use (AW-39).
func (s *Scheduler) handOverAs(ctx context.Context, p config.Project, run model.Run, reason string,
	why model.RolloverReason, fallback model.TaskState, diagnosis bool) error {
	var o handOpts
	if diagnosis {
		o = handOpts{diagnosis: true, upgrade: true, failures: true, notes: []string{DiagnosisNote}}
	}
	return s.handOverWith(ctx, p, run, reason, why, fallback, o)
}

// handOpts shape a handover: the fresh run may start on the upgrade model, carry notes as open items and the
// failed CI log, and a diagnosis run records its single use; counts are the gate counters the fresh run starts with.
type handOpts struct {
	diagnosis bool
	upgrade   bool
	failures  bool
	notes     []string
	counts    model.Budget
}
