package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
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
	now := s.d.Clock.Now()
	out, ok := s.hygieneDown[run.TaskID]
	if !ok {
		out.since = now
	}
	out.fails++
	ends := out.since.Add(p.Gate.NetworkOutage.Std())
	if !now.Before(ends) {
		delete(s.hygieneDown, run.TaskID)
		return false, fmt.Errorf("%d reads over %s, gate.network_outage is %s: %w", out.fails, now.Sub(out.since),
			p.Gate.NetworkOutage.Std(), cause)
	}
	s.hygieneDown[run.TaskID] = out
	wait := min(gate.RetryInterval<<(out.fails-1), gate.NetworkBackoffMax, ends.Sub(now))
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: PR hygiene met a failed read, reading again",
		"pr", ref, "fails", out.fails, "wait", wait, "err", cause)
	return true, s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: kind,
			DueAt: now.Add(wait)}); err != nil {
			return fmt.Errorf("arm %s: %w", kind, err)
		}
		return nil
	})
}
