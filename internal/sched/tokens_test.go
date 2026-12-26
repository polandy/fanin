package sched

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
)

func (h *harness) tokenTotals() map[model.Phase]model.TokenTotal {
	h.t.Helper()
	all, err := h.st.TokenTotals(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[model.Phase]model.TokenTotal{}
	for _, g := range all {
		out[g.Phase] = g
	}
	return out
}

func TestTokenAccounting(t *testing.T) {
	parallel(t)
	t.Run("OB-6_a_pick_lands_in_the_ledger_with_the_pickers_model_and_the_tasks_shape", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Roles.Picker.Model = modelHaiku
		h := newHarness(t, cfg)
		h.pk.res = pick.Result{Idle: true, Reason: textNoTodo,
			Usage: headless.Usage{Input: 10, Output: 5, CacheCreation: 2, CacheRead: 100}}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.taskIn("a1", model.TaskDone))
		want := model.TokenTotal{Project: "alpha", Shape: model.ShapePR, Model: modelHaiku, Phase: model.PhasePick, Calls: 1,
			TokenCount: model.TokenCount{Input: 10, CacheCreation: 2, CacheRead: 100, Output: 5}}
		if diff := cmp.Diff(want, h.tokenTotals()[model.PhasePick]); diff != "" {
			t.Errorf("pick totals (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-6_a_pick_without_a_usage_reading_is_reported_missing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Idle: true, Reason: textNoTodo, Usage: headless.Usage{Missing: true}}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.taskIn("a1", model.TaskDone))
		if got := h.tokenTotals()[model.PhasePick]; got.Missing != 1 || got.Total() != 0 {
			t.Errorf("pick totals = %+v, want one missing reading and no tokens", got)
		}
		if got := h.usage("a1"); len(got) != 1 || got[0].Missing != 1 {
			t.Errorf("token_usage telemetry = %+v, want one row naming the missing reading", got)
		}
	})

	t.Run("OB-6_worker_tokens_split_into_implementation_and_each_fix_round", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.start()
		run := r.startPR("a1", "")
		add := func(in, out int64) {
			r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.AddWorkerTokens(ctx, run.ID, in, out) })
		}
		add(100, 10)
		r.redRound(run, 1)
		add(30, 3)
		r.redRound(run, 2)
		add(20, 2)
		got := r.tokenTotals()
		if g := got[model.PhaseImplementation].TokenCount; g.Input != 100 || g.Output != 10 {
			t.Errorf("implementation = %+v, want 100 in and 10 out", g)
		}
		fix := got[model.PhaseFix]
		if fix.Input != 50 || fix.Output != 5 || fix.Calls != 2 {
			t.Errorf("fix = %+v, want two rounds with 50 in and 5 out", fix)
		}
	})
}

// quality returns the task's quality record from the per-task ledger.
func (h *harness) quality(id model.TaskID) model.TaskQuality {
	h.t.Helper()
	all, err := h.st.TaskTokens(h.t.Context(), taskTokensProbe)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, tt := range all {
		if tt.TaskID == id {
			return tt.Quality
		}
	}
	h.t.Fatalf("task %s has no ledger row", id)
	return model.TaskQuality{}
}

const taskTokensProbe = 10

func TestTaskQuality(t *testing.T) {
	parallel(t)
	cases := []struct {
		name string
		prs  []forge.PR
		want model.TaskQuality
	}{
		{"OB-10_a_green_first_review_is_ready", []forge.PR{greenPR()},
			model.TaskQuality{FirstReview: model.ReviewReady}},
		{"OB-10_a_red_review_then_green_keeps_not_ready", []forge.PR{reviewRedPR(), greenPR()},
			model.TaskQuality{FirstReview: model.ReviewNotReady, FixRounds: 1}},
		{"OB-10_red_ci_runs_are_counted_and_leave_the_review_open", []forge.PR{redPR(), redPR(), fixedHeadPR()},
			model.TaskQuality{FirstReview: model.ReviewReady, FixRounds: 2, RedCI: 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig(), tc.prs...)
			r.start()
			run := r.startPR("a1", "")
			r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.AddWorkerTokens(ctx, run.ID, 1, 1) })
			for i := 1; i < len(tc.prs); i++ {
				r.redRound(run, i)
			}
			r.report(run, donePR)
			r.until(r.taskIn("a1", model.TaskDone))
			if diff := cmp.Diff(tc.want, r.quality("a1")); diff != "" {
				t.Errorf("quality (-want +got):\n%s", diff)
			}
		})
	}
}
