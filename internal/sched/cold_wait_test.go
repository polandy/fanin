package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	coldTokens   = 60_000
	bigContext   = 150_000
	smallContext = 20_000
	fixLead      = "The gate of your PR is red"
	pastTTL      = 6 * time.Minute
	withinTTL    = 2 * time.Minute
)

// coldConfig is mergeConfig with a waiting GitHub gate and the cold handover on.
func coldConfig() config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	cfg.Projects[0].Budgets.ColdHandoverTokens = coldTokens
	return cfg
}

// withContext stores tokens as the context of the run's last response.
func (r *mergeRig) withContext(id model.RunID, tokens int64) {
	r.t.Helper()
	b := r.run(id).Budget
	b.SeenInput = tokens
	r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBudget(ctx, id, b) })
}

// redAfter reports the PR on a pending gate, turns CI red and lets wait pass before the gate reads it again.
func (r *mergeRig) redAfter(run model.Run, wait time.Duration) {
	r.t.Helper()
	r.report(run, donePR)
	r.until(r.taskIn(run.TaskID, model.TaskGating))
	r.noBackground()
	prIs(buildRedPR("h1"))(r, nil)
	r.advance(wait)
}

// see SCENARIOS AW-64
func TestColdGateWait(t *testing.T) {
	parallel(t)
	t.Run("AW-64_a_red_after_a_wait_past_the_cache_ttl_hands_a_large_context_over_with_the_nudge_first", func(t *testing.T) {
		r := prRig(t, coldConfig(), pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.withContext(run.ID, bigContext)
		r.redAfter(run, pastTTL)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		old := r.run(run.ID)
		if old.State != model.RunRolledOver {
			t.Errorf("run 1 = %s, want rolled_over", old.State)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts to the cold session = %q, want none", got)
		}
		starts := r.rt.starts()
		if got := starts[len(starts)-1].Prompt; !strings.Contains(got, ColdFirstInstruction) ||
			!strings.Contains(got, fixLead) {
			t.Errorf("fresh run prompt = %q, want the fix nudge as its first instruction", got)
		}
		if got := r.run(RunID("a1", 2)).Budget.FixRounds; got != 1 {
			t.Errorf("run 2 fix rounds = %d, want the 1 round carried over", got)
		}
		reasons := r.rolloverReasons("a1")
		if len(reasons) != 1 || reasons[0] != string(model.RolloverCacheCold) {
			t.Errorf("rollover reasons = %q, want [%s]", reasons, model.RolloverCacheCold)
		}
	})

	keep := []struct {
		name    string
		cfg     func(*config.Config)
		kind    string
		context int64
		wait    time.Duration
	}{
		{"AW-64_a_red_within_the_cache_ttl_nudges_the_warm_session", nil, "", bigContext, withinTTL},
		{"AW-64_a_small_context_is_nudged_after_a_long_wait", nil, "", smallContext, pastTTL},
		{"AW-64_cold_handover_tokens_0_turns_it_off", func(c *config.Config) { c.Projects[0].Budgets.ColdHandoverTokens = 0 },
			"", bigContext, pastTTL},
		{"AW-64_a_task_at_max_runs_per_task_is_nudged", func(c *config.Config) { c.Projects[0].Budgets.MaxRunsPerTask = 1 },
			"", bigContext, pastTTL},
		{"AW-64_a_1h_cache_ttl_keeps_a_six_minute_wait_warm", func(c *config.Config) {
			k := c.WorkerKinds[kindCC]
			k.CacheTTL = model.CacheTTLLongName
			c.WorkerKinds[kindCC] = k
		}, "", bigContext, pastTTL},
		{"AW-64_an_opencode_run_is_nudged", nil, kindOC, bigContext, pastTTL},
	}
	for _, tt := range keep {
		t.Run(tt.name, func(t *testing.T) {
			cfg := coldConfig()
			if tt.cfg != nil {
				tt.cfg(&cfg)
			}
			r := prRig(t, cfg, pendingPR())
			r.start()
			run := r.startPR("a1", tt.kind)
			r.withContext(run.ID, tt.context)
			r.redAfter(run, tt.wait)
			if got := r.nudgedWith(run, 1); !strings.Contains(got, fixLead) {
				t.Errorf("nudge = %q, want the fix nudge", got)
			}
			r.until(r.runIn(run.ID, model.RunWorking))
			r.quiet()
			if got := r.rolloverReasons("a1"); len(got) != 0 {
				t.Errorf("rollover reasons = %q, want none", got)
			}
		})
	}
}

// rolloverReasons lists the reason attrs of task id's rolled-over runs, in order.
func (r *mergeRig) rolloverReasons(id model.TaskID) []string {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventRunState && ev.Attrs[model.AttrRunState] == string(model.RunRolledOver) {
			out = append(out, ev.Attrs[model.AttrReason])
		}
	}
	return out
}
