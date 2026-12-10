package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// BusySignal names a fact, readable without a model, that shows a worker with no heartbeat is busy.
type BusySignal string

// The signals a BusyProbe reports; their text is the stall's spared line.
const (
	BusyToolCall BusySignal = "tool call in flight"
	BusyChildCPU BusySignal = "child process using cpu"
)

// BusyProbe reads whether run's session is busy; "" means every signal is silent. A read that fails is an error,
// never a verdict.
type BusyProbe interface {
	Busy(ctx context.Context, run model.Run) (BusySignal, error)
}

// busyReason says why a run with no heartbeat is busy, or "": its task holds an unexpired lease (a verification
// or other background activity) or the probe sees a tool call or a working child process (AW-33).
func (s *Scheduler) busyReason(ctx context.Context, id model.TaskID, run model.Run) (string, error) {
	if slices.Contains(s.d.Drain.Verifying(), string(run.ID)) {
		return spareVerify, nil
	}
	now := s.d.Clock.Now()
	leases, err := s.d.Store.Leases(ctx)
	if err != nil {
		return "", fmt.Errorf("sched: read the leases of task %s: %w", id, err)
	}
	for _, l := range leases {
		if l.TaskID == id && !l.Expired(now) {
			return spareLease, nil
		}
	}
	if s.d.Busy == nil {
		return "", nil
	}
	sig, err := s.d.Busy.Busy(ctx, run)
	if err != nil {
		return "", fmt.Errorf("sched: read the busy signals of run %s: %w", run.ID, err)
	}
	return string(sig), nil
}
