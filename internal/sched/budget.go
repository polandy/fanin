package sched

import (
	"cmp"
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The context compaction of a Claude run that would otherwise hand over on a full context (SCENARIOS AW-37).
const (
	// CompactionsPerRun is how often one run compacts its context; the next full context hands it over.
	CompactionsPerRun = 2
	// CompactCommand is the prompt that compacts a Claude session in place.
	CompactCommand = "/compact Keep the task, the branch, the PR, the open steps and the last failures."
	// CompactDetail is the detail of the worker_nudged event a compaction appends.
	CompactDetail = "compact"
	// TokenBudgetKey is the config key whose limit a spent token budget names.
	TokenBudgetKey = "budgets.max_tokens_per_run"
)

// spent names the run budget b has used up under lim and its rollover reason, or "" while every one is left
// (concept C-BUDGET). The token budget counts billable-weighted tokens, not cached input (SCENARIOS AW-38).
func spent(b model.Budget, lim config.Budgets) (string, model.RolloverReason) {
	switch {
	case b.BillableTokens >= lim.MaxTokensPerRun:
		return fmt.Sprintf("token budget spent: %d of %d billable-weighted tokens (%s)", b.BillableTokens,
			lim.MaxTokensPerRun, TokenBudgetKey), model.RolloverTokenBudget
	case b.ContextPct >= lim.RolloverPct:
		return fmt.Sprintf("context %d%% full, roll-over at %d%%", b.ContextPct, lim.RolloverPct),
			model.RolloverContextFull
	case b.FixRounds > lim.FixRoundsPerRun:
		return fmt.Sprintf("fix budget spent: fix round %d of %d", b.FixRounds, lim.FixRoundsPerRun),
			model.RolloverFixBudget
	}
	return "", ""
}

// checkBudgets checks each run whose budget moved since the last pass (SCENARIOS UI-R09). A held project keeps its
// checks; one that fails is held and retried, never dropped.
func (s *Scheduler) checkBudgets(ctx context.Context) error {
	checks, err := s.d.Store.BudgetChecks(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the budget checks: %w", err)
	}
	for _, c := range checks {
		p, ok := s.project(c.Project)
		if !ok || s.errHeld(c.Project) {
			continue
		}
		ev := model.Event{Type: model.EventTokenUsage, Project: c.Project, TaskID: c.TaskID, RunID: c.RunID}
		if err := s.checkBudget(ctx, p, ev); err != nil {
			if ctx.Err() != nil {
				return err
			}
			s.holdProject(ctx, c.Project, s.logFor(c.Project, c.TaskID, c.RunID), err)
			continue
		}
		if err := s.d.Store.ClearBudgetCheck(ctx, c); err != nil {
			return fmt.Errorf("sched: %w", err)
		}
	}
	return nil
}

// checkBudget hands a live run whose budget is spent over to a fresh run, or pauses its task once the task has
// used max_runs_per_task runs; a reported run is gated, never paused (AW-15).
func (s *Scheduler) checkBudget(ctx context.Context, p config.Project, ev model.Event) error {
	run, ok, err := s.liveRun(ctx, ev.TaskID, ev.RunID)
	if err != nil || !ok || run.State == model.RunReported {
		return err
	}
	if err := s.measuredBudget(ctx, p, run); err != nil {
		return err
	}
	b, lim := run.Budget, p.Budgets
	if b.Compacting && b.ContextPct < lim.RolloverPct {
		return s.compacted(ctx, run)
	}
	reason, why := spent(b, lim)
	if reason == "" {
		return nil
	}
	if b.BillableTokens < lim.MaxTokensPerRun && b.FixRounds <= lim.FixRoundsPerRun {
		if b.Compacting {
			return nil
		}
		ok, err := s.compactable(ctx, p, run)
		if err != nil {
			return err
		}
		if ok {
			return s.compact(ctx, p, run)
		}
	}
	if err := escalateSpent(ctx, &s.d, p, run, why); err != nil {
		return err
	}
	return s.handOver(ctx, p, run, reason, why, model.TaskPaused)
}

// measuredBudget warns once per level when run's billable tokens reach 3x or 6x the ledger median of its project,
// shape and model; fewer than model.MinBudgetSamples finished runs measure nothing (SCENARIOS AW-61). It is a
// warning only: the hard stop stays max_tokens_per_run.
func (s *Scheduler) measuredBudget(ctx context.Context, p config.Project, run model.Run) error {
	if run.Budget.BillableTokens <= 0 {
		return nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	median, known, err := s.d.Store.NeedTokens(ctx, p.Name, task.Shape, task.Model(), model.MinBudgetSamples)
	if err != nil {
		return fmt.Errorf("sched: measure the token budget of run %s: %w", run.ID, err)
	}
	if !known {
		return nil
	}
	levels := model.OverBudget(run.Budget.BillableTokens, median)
	if len(levels) == 0 {
		return nil
	}
	prior, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventTokenOverBudget)
	if err != nil {
		return fmt.Errorf("sched: read the token budget warnings of %s: %w", run.TaskID, err)
	}
	warned := map[string]bool{}
	for _, ev := range prior {
		if ev.RunID == run.ID {
			warned[ev.Attrs[model.AttrBudgetLevel]] = true
		}
	}
	for _, l := range levels {
		if warned[l.Name] {
			continue
		}
		if err := s.warnOverBudget(ctx, p, run, l, median); err != nil {
			return err
		}
	}
	return nil
}

// warnOverBudget appends the token_over_budget event of level l and counts it.
func (s *Scheduler) warnOverBudget(ctx context.Context, p config.Project, run model.Run, l model.BudgetLevel,
	median int64) error {
	tokens := run.Budget.BillableTokens
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTokenOverBudget, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: model.DescribeOverBudget(l, tokens, median),
			Attrs: model.Attrs{model.AttrBudgetLevel: l.Name, model.AttrBudgetMedian: strconv.FormatInt(median, 10),
				model.AttrBudgetTokens: strconv.FormatInt(tokens, 10)}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the %s token budget warning of run %s: %w", l.Name, run.ID, err)
	}
	s.d.Stats.TokenOverBudget(l.Name)
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: "+model.DescribeOverBudget(l, tokens, median))
	return nil
}

// compactable says whether run may compact its full context in place: a Claude run with compactions left.
func (s *Scheduler) compactable(ctx context.Context, p config.Project, run model.Run) (bool, error) {
	if run.Budget.Compactions >= CompactionsPerRun {
		return false, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	return cmp.Or(task.WorkerKind, p.WorkerKind) != intake.KindOpencode, nil
}

// compact counts a compaction and sends the worker the compact command; a lost prompt fails the run (AW-37).
func (s *Scheduler) compact(ctx context.Context, p config.Project, run model.Run) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.Run(ctx, run.ID)
		if err != nil {
			return err
		}
		cur.Budget.Compactions++
		cur.Budget.Compacting = true
		if err := tx.SetRunCounts(ctx, run.ID, cur.Budget); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: CompactDetail, Attrs: model.Attrs{model.AttrKind: string(model.NudgeKindCompact)}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the compaction of run %s: %w", run.ID, err)
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: compacting the context", "agent", run.Worker.Agent,
		"context_pct", run.Budget.ContextPct)
	h := handle(p.Name, run)
	s.goCounted(ctx, log, func(ctx context.Context) {
		err := promptSubmitted(ctx, s.d.Runtime, log, h, CompactCommand)
		s.post(ctx, func(ctx context.Context) {
			if err != nil && ctx.Err() == nil {
				s.nudgeFailed(ctx, p, run, err)
			}
		})
	})
	return nil
}

// compacted ends the run's compaction once its context is below rollover_pct again.
func (s *Scheduler) compacted(ctx context.Context, run model.Run) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.Run(ctx, run.ID)
		if err != nil {
			return err
		}
		cur.Budget.Compacting = false
		return tx.SetRunCounts(ctx, run.ID, cur.Budget)
	})
	if err != nil {
		return fmt.Errorf("sched: end the compaction of run %s: %w", run.ID, err)
	}
	return nil
}

// liveRun reads the task's run id if it is the latest one, not ended, and its task is running or gating.
func (s *Scheduler) liveRun(ctx context.Context, task model.TaskID, id model.RunID) (model.Run, bool, error) {
	t, err := s.d.Store.Task(ctx, task)
	if err != nil {
		return model.Run{}, false, fmt.Errorf("sched: read task %s: %w", task, err)
	}
	runs, err := s.d.Store.Runs(ctx, task)
	if err != nil {
		return model.Run{}, false, fmt.Errorf("sched: read the runs of %s: %w", task, err)
	}
	if len(runs) == 0 || (t.State != model.TaskRunning && t.State != model.TaskGating) {
		return model.Run{}, false, nil
	}
	run := runs[len(runs)-1]
	if run.ID != id || run.State.Terminal() || run.State == model.RunStarting {
		return model.Run{}, false, nil
	}
	return run, true, nil
}
