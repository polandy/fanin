package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// retryHygieneOutage keeps a task whose PR hygiene met a forge network failure gating: the head is read again behind
// a head_retry timer with the gate's capped backoff, until gate.network_outage is spent. It reports false for any
// other error and once the bound is spent, and the caller asks the owner (SCENARIOS PH-14, PH-15); the error it
// returns with false is the cause, saying how long and how often the reads were tried.
func (s *Scheduler) retryHygieneOutage(ctx context.Context, p config.Project, run model.Run, ref string,
	cause error) (bool, error) {
	if !forge.Transient(cause) {
		return false, cause
	}
	due, spent := s.outageWait(p, s.hygieneDown, run.TaskID, cause)
	if spent != nil {
		return false, spent
	}
	now := s.d.Clock.Now()
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: PR hygiene met a forge network failure, reading again",
		"pr", ref, "fails", s.hygieneDown[run.TaskID].fails, "wait", due.Sub(now), "err", cause)
	return true, s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: TimerHeadRetry,
			DueAt: due}); err != nil {
			return fmt.Errorf("arm head_retry: %w", err)
		}
		return nil
	})
}
