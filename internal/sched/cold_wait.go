package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// The cold gate wake (SCENARIOS AW-64).
const (
	// ColdFirstInstruction leads the handover note that carries a gate red's nudge into the fresh run of a cold wait.
	ColdFirstInstruction = "Your first instruction (the gate answered after the previous session's prompt cache " +
		"expired, so you continue in a fresh session): "
	// ColdDetail is the rollover detail of a cold wake; the wait and the cache TTL follow.
	ColdDetail = "gate red after %s idle, past the %s prompt cache"
)

// coldWait is how long run's task has been gating and the cache TTL of its kind; ok says the wake is cold: the
// handover is on, the run's last context is at least cold_handover_tokens, the wait is past the TTL, the kind is no
// opencode kind, the run is not at work and the task has a run left.
func (s *Scheduler) coldWait(ctx context.Context, p config.Project, run model.Run) (wait, ttl time.Duration,
	ok bool, err error) {
	least := p.Budgets.ColdHandoverTokens
	if least <= 0 || run.Budget.SeenInput < least {
		return 0, 0, false, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return 0, 0, false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	if task.State != model.TaskGating || kind == intake.KindOpencode {
		return 0, 0, false, nil
	}
	wait, ttl = s.d.Clock.Now().Sub(task.StateSince), s.d.Config.WorkerKinds[kind].CacheTTLDuration()
	if wait <= ttl {
		return wait, ttl, false, nil
	}
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return 0, 0, false, fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if slices.ContainsFunc(runs, func(r model.Run) bool { return r.ID == run.ID && atWork(r) }) {
		return wait, ttl, false, nil
	}
	return wait, ttl, len(runs) < p.Budgets.MaxRunsPerTask, nil
}

// coldWake reports whether a gate red hands run over instead of waking its cold session (SCENARIOS AW-64).
func (s *Scheduler) coldWake(ctx context.Context, p config.Project, run model.Run) (bool, error) {
	_, _, ok, err := s.coldWait(ctx, p, run)
	return ok, err
}

// coldHandover counts the gate red's nudge on run and continues the task in a fresh run whose first instruction is
// the nudge; the fresh run starts with run's fix rounds and review nudges, so the gate's budgets stay as they are.
func (s *Scheduler) coldHandover(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
	failures bool, count func(*model.Budget), also func(ctx context.Context, tx *store.Tx) error) error {
	wait, ttl, _, err := s.coldWait(ctx, p, run)
	if err != nil {
		return err
	}
	v.Repo, v.Base = p.Path, p.Base
	text, err := prompt.Render(name, v)
	if err != nil {
		return fmt.Errorf("sched: cold handover of run %s: %w", run.ID, err)
	}
	kind, err := nudgeKind(name)
	if err != nil {
		return fmt.Errorf("sched: cold handover of run %s: %w", run.ID, err)
	}
	var counts model.Budget
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := recordNudge(ctx, tx, p, run, name, kind, count, nudgePlan{}); err != nil {
			return err
		}
		cur, err := tx.Run(ctx, run.ID)
		counts = model.Budget{FixRounds: cur.Budget.FixRounds, ReviewNudges: cur.Budget.ReviewNudges}
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the nudge of run %s: %w", run.ID, err)
	}
	reason := fmt.Sprintf(ColdDetail, wait.Round(time.Second), ttl)
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: cold gate wake, continuing in a fresh run",
		"agent", run.Worker.Agent, "nudge", string(name), "context", run.Budget.SeenInput)
	return s.handOverWith(ctx, p, run, reason, model.RolloverCacheCold, model.TaskNeedsOwner,
		handOpts{failures: failures, notes: []string{ColdFirstInstruction + text}, counts: counts, also: also})
}
