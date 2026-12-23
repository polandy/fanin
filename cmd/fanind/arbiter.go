package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// arbiters is the scheduler's arbiter seam: the arbiter agent on the project's arbiter model, in the project's
// checkout (SCENARIOS OC-31).
type arbiters struct {
	a      *arbiter.Arbiter
	events storeEvents
	forges *forges
}

var _ sched.Arbiter = (*arbiters)(nil)

// newArbiters returns the arbiter; st records each ruling's token usage.
func newArbiters(runner runtime.Runner, st *store.Store, fg *forges) *arbiters {
	return &arbiters{a: arbiter.New(headless.New(runner)), events: storeEvents{st: st}, forges: fg}
}

// Rule asks the arbiter for its ruling on in.Ledger and books its token usage on the task.
func (r *arbiters) Rule(ctx context.Context, p config.Project, run model.Run, in arbiter.Input) (arbiter.Result, error) {
	p, err := r.forges.control(p)
	if err != nil {
		return arbiter.Result{}, err
	}
	res, u, err := r.a.Rule(ctx, arbiter.Config{Model: p.ArbiterModel, Timeout: p.ReviewTimeout.Std()}, p.Path, in)
	rec := model.TokenUsage{Project: p.Name, TaskID: run.TaskID, RunID: run.ID, Model: p.ArbiterModel,
		Phase: model.PhaseReview, Label: "arbiter of " + string(run.TaskID),
		TokenCount: model.TokenCount{Input: int64(u.Input), CacheCreation: int64(u.CacheCreation),
			CacheRead: int64(u.CacheRead), Output: int64(u.Output)}}
	if u.Missing {
		rec.Missing = 1
	}
	if u.Total() > 0 || u.Missing {
		if uerr := r.events.RecordUsage(context.WithoutCancel(ctx), rec); uerr != nil && err == nil {
			err = fmt.Errorf("fanind: record the usage of the arbiter of %s: %w", run.TaskID, uerr)
		}
	}
	return res, err
}
