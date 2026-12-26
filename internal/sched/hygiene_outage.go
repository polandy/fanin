package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// retryHygieneOutage keeps a task whose PR hygiene met a forge network failure or an unreadable worktree (SCENARIOS
// PH-24) waiting: it is tried again behind a timer of kind with the gate's capped backoff, until gate.network_outage is
// spent. It reports false for any
// other error and once the bound is spent, and the caller asks the owner (SCENARIOS PH-14, PH-15); the error it
// returns with false is the cause, saying how long and how often the reads were tried.
func (s *Scheduler) retryHygieneOutage(ctx context.Context, p config.Project, run model.Run, ref, kind string,
	cause error) (bool, error) {
	if !forge.Transient(cause) && !errors.Is(cause, hygiene.ErrStatus) {
		return false, cause
	}
	due, spent := s.outageWait(p, s.hygieneDown, run.TaskID, cause)
	if spent != nil {
		return false, spent
	}
	now := s.d.Clock.Now()
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: PR hygiene met a failed read, reading again",
		"pr", ref, "fails", s.hygieneDown[run.TaskID].fails, "wait", due.Sub(now), "err", cause)
	return true, s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: kind,
			DueAt: due}); err != nil {
			return fmt.Errorf("arm %s: %w", kind, err)
		}
		return nil
	})
}
