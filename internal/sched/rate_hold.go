package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// rateHold is the account-wide hold on forge calls after a rate limit (SCENARIOS GH-95).
type rateHold struct {
	// until is when the hold lifts: the reset plus gate.RateLimitMargin; zero without a hold.
	until time.Time
	// project and task carry the hold's lifted event, as they carried its started event.
	project string
	task    model.TaskID
}

// startRateHold holds every gate forge call until the reset of a rate limit plus the margin. A later limit extends
// a hold; only the start of a hold appends an event.
func (s *Scheduler) startRateHold(ctx context.Context, p config.Project, run model.Run, reset time.Time) error {
	until := reset.Add(gate.RateLimitMargin)
	if s.heads.forge.until.After(until) {
		return nil
	}
	started := s.heads.forge.until.IsZero()
	s.heads.forge.until = until
	if !started {
		return nil
	}
	s.heads.forge.project, s.heads.forge.task = p.Name, run.TaskID
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: forge rate limited, holding forge calls", "until", until)
	detail := fmt.Sprintf("forge calls held until %s: the account is rate limited", reset.UTC().Format(forge.RateLimitClockFormat))
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventForgeHoldStarted, Project: p.Name,
			TaskID: run.TaskID, RunID: run.ID, Detail: detail})
		return err
	})
}

// rateHeld reports whether the account's hold keeps run from calling the forge; it then arms a timer of kind at the
// end of the hold. The first call after the hold ends lifts it with one event.
func (s *Scheduler) rateHeld(ctx context.Context, p config.Project, run model.Run, kind string) (bool, error) {
	if s.heads.forge.until.IsZero() {
		return false, nil
	}
	if now := s.d.Clock.Now(); !now.Before(s.heads.forge.until) {
		hold := s.heads.forge
		s.heads.forge = rateHold{}
		return false, s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventForgeHoldLifted, Project: hold.project,
				TaskID: hold.task, Detail: "forge calls resume: the rate limit is over"})
			return err
		})
	}
	return true, s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: kind, DueAt: s.heads.forge.until})
		return err
	})
}
