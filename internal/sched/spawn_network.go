package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// NetworkRetryDetail leads the detail of a run whose spawn met a network outage; its task stays queued (SCENARIOS SP-32).
const NetworkRetryDetail = "git network down: "

// netOutage is one task's spawn outage: when it began and how many spawns it spoiled.
type netOutage struct {
	since time.Time
	fails int
	// head is the PR head a review, verify or catch-up met the outage on.
	head string
}

// retryNetwork ends the run failed and keeps its task queued behind a spawn_retry timer, backing off like the gate
// until gate.network_outage is spent; it reports whether it did (SCENARIOS SP-32).
func (s *Scheduler) retryNetwork(ctx context.Context, p config.Project, run model.Run, cause error) bool {
	now := s.d.Clock.Now()
	out, ok := s.netDown[run.TaskID]
	if !ok {
		out.since = now
	}
	out.fails++
	ends := out.since.Add(p.Gate.NetworkOutage.Std())
	if !now.Before(ends) {
		return false
	}
	wait := min(gate.RetryInterval<<(out.fails-1), gate.NetworkBackoffMax, ends.Sub(now))
	detail := fmt.Sprintf("%s%s: %v", NetworkRetryDetail, run.Worker.Agent, cause)
	queued := false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.Run(ctx, run.ID)
		if err != nil || cur.State.Terminal() {
			return err
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunFailed, detail); err != nil {
			return err
		}
		queued = true
		if err := tx.SetTaskState(ctx, run.TaskID, model.TaskQueued, detail); err != nil {
			return err
		}
		_, err = tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: TimerSpawnRetry, DueAt: now.Add(wait)})
		return err
	})
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: record the network retry of %s: %w", run.ID, err))
		return true
	}
	if queued {
		s.netDown[run.TaskID] = out
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: spawn met a network outage, task queued again",
			"agent", run.Worker.Agent, "fails", out.fails, "wait", wait, "err", cause)
	}
	return true
}

// fireSpawnRetry ends the backoff: the timer goes and the next dispatch picks the queued task up.
func (s *Scheduler) fireSpawnRetry(ctx context.Context, _ config.Project, t store.Timer) error {
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.DisarmTimer(ctx, t.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return nil
	})
}

// backingOff is the set of tasks an armed spawn_retry timer holds back from dispatch.
func (s *Scheduler) backingOff(ctx context.Context, project string) (map[model.TaskID]bool, error) {
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the armed timers: %w", err)
	}
	held := map[model.TaskID]bool{}
	for _, t := range armed {
		if t.Project == project && t.Kind == TimerSpawnRetry {
			held[t.TaskID] = true
		}
	}
	return held, nil
}
