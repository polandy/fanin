package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// deferRateLimit defers a gate step that failed on a forge rate limit: the task keeps its state, the head is read
// again at the reset (TimerHeadRetry), and a forge_rate_limited event names the wait. No question, no counted
// read. It reports false for any other error (SCENARIOS GH-35).
func (s *Scheduler) deferRateLimit(ctx context.Context, p config.Project, run model.Run, ref string,
	err error) (bool, error) {
	until, ok := forge.RateLimitUntil(err)
	if !ok {
		return false, nil
	}
	if now := s.d.Clock.Now(); !until.After(now) {
		until = now.Add(forge.RateLimitDefaultWait)
	}
	detail := fmt.Sprintf("forge rate limited until %s: %s waits", until.UTC().Format(forge.RateLimitClockFormat), ref)
	if err := s.startRateHold(ctx, p, run, until); err != nil {
		return true, err
	}
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: forge rate limited, gate step deferred", "pr", ref,
		"until", until)
	return true, s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventForgeRateLimited, Project: p.Name,
			TaskID: run.TaskID, RunID: run.ID, Detail: detail}); err != nil {
			return err
		}
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: TimerHeadRetry, DueAt: until.Add(gate.RateLimitMargin)})
		return err
	})
}
