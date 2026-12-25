package sched

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
)

// timing reads the value of series from a scrape of the harness's timings; a missing series is -1.
func (h *harness) timing(series string) float64 {
	h.t.Helper()
	return h.timingsOf(series)[0]
}

// timingsOf reads every series from one scrape, so a loop step between two reads cannot skew a difference.
func (h *harness) timingsOf(series ...string) []float64 {
	h.t.Helper()
	var buf bytes.Buffer
	if err := metrics.Write(h.t.Context(), &buf, h.st, metrics.WithTimings(h.timings)); err != nil {
		h.t.Fatalf("metrics.Write: %v", err)
	}
	out := make([]float64, len(series))
	for i, name := range series {
		out[i] = -1
		for _, line := range strings.Split(buf.String(), "\n") {
			if v, ok := strings.CutPrefix(line, name+" "); ok {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil {
					h.t.Fatalf("series %s: %v", name, err)
				}
				out[i] = n
			}
		}
	}
	return out
}

func (h *harness) wantTimings(want map[string]float64) {
	h.t.Helper()
	for series, v := range want {
		if got := h.timing(series); got != v {
			h.t.Errorf("%s = %v, want %v", series, got, v)
		}
	}
}

// see SCENARIOS OB-31
func TestGateTimingsOB31(t *testing.T) {
	parallel(t)
	t.Run("OB-31_the_CI_wait_runs_from_the_gate_start_to_its_final_read", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		r.advance(20 * time.Minute)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantTimings(map[string]float64{
			`fanin_gate_ci_wait_seconds_bucket{le="900"}`:  0,
			`fanin_gate_ci_wait_seconds_bucket{le="1800"}`: 1,
			`fanin_gate_ci_wait_seconds_count`:             1,
			`fanin_gate_ci_wait_seconds_sum`:               1200,
		})
	})

	t.Run("OB-31_a_review_run_observes_its_duration", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		r.clk.Advance(150 * time.Second)
		close(rv.hold)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantTimings(map[string]float64{
			`fanin_review_seconds_bucket{le="120"}`: 0,
			`fanin_review_seconds_bucket{le="300"}`: 1,
			`fanin_review_seconds_count`:            1,
			`fanin_review_seconds_sum`:              150,
		})
	})
}

// see SCENARIOS OB-32
func TestMergeTimingsOB32(t *testing.T) {
	parallel(t)
	t.Run("OB-32_a_merge_observes_its_time_to_merge_and_fix_rounds", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR(), greenPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		r.advance(2 * time.Hour)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantTimings(map[string]float64{
			`fanin_time_to_merge_seconds_bucket{le="3600"}`: 0,
			`fanin_time_to_merge_seconds_bucket{le="7200"}`: 1,
			`fanin_time_to_merge_seconds_count`:             1,
			`fanin_gate_fix_rounds_bucket{le="0"}`:          1,
			`fanin_gate_fix_rounds_count`:                   1,
		})
	})

	t.Run("OB-32_fix_rounds_sum_over_the_runs_of_the_merged_task", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR(), redPR(), fixedHeadPR())
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.redRound(run, 2)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantTimings(map[string]float64{
			`fanin_gate_fix_rounds_bucket{le="1"}`: 0,
			`fanin_gate_fix_rounds_bucket{le="2"}`: 1,
			`fanin_gate_fix_rounds_count`:          1,
			`fanin_gate_fix_rounds_sum`:            2,
		})
	})
}

// see SCENARIOS OB-34
func TestLoopStepTimingOB34(t *testing.T) {
	parallel(t)
	t.Run("OB-34_each_loop_step_observes_its_duration", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.beforeSpawn = func(model.TaskID) { h.clk.Advance(2 * time.Second) }
		h.start()
		h.startOwner("a1")
		h.quiet()
		b := h.timingsOf(`fanin_loop_step_seconds_bucket{le="5"}`, `fanin_loop_step_seconds_bucket{le="1"}`)
		slow := b[0] - b[1]
		if slow != 1 {
			t.Errorf("steps between 1 s and 5 s = %v, want the one step that spawned", slow)
		}
		if n := h.timing(`fanin_loop_step_seconds_count`); n < 2 {
			t.Errorf("loop steps observed = %v, want every step", n)
		}
	})
}

// see SCENARIOS OB-36
func TestStoreRowsOB36(t *testing.T) {
	parallel(t)
	t.Run("OB-36_the_reconcile_tick_samples_the_row_counts", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop, State: model.TaskBacklog})
		h.addTask(model.Task{ID: "a2", Title: titleLoop, State: model.TaskBacklog})
		h.advance(ReconcileEvery)
		h.until(func() bool { return h.timing(`fanin_store_rows{table="tasks"}`) == 2 })
		if n := h.timing(`fanin_store_row_errors_total`); n != 0 {
			t.Errorf("row count errors = %v, want 0", n)
		}
	})

	t.Run("OB-36_no_count_starts_while_a_retention_pass_is_due", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.noBackground()
		h.renamed("telemetry")
		sampleAt := func(due time.Duration) {
			h.onLoop(func(ctx context.Context) {
				was := h.s.retentionAt
				h.s.retentionAt = h.clk.Now().Add(due)
				h.s.sampleRows(ctx)
				h.s.retentionAt = was
			})
			h.noBackground()
		}
		sampleAt(0)
		h.wantTimings(map[string]float64{`fanin_store_row_errors_total`: 0})
		sampleAt(time.Hour)
		h.wantTimings(map[string]float64{`fanin_store_row_errors_total`: 1})
	})

	t.Run("OB-36_a_failed_count_keeps_the_last_ones_and_is_counted_and_logged", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop, State: model.TaskBacklog})
		h.advance(ReconcileEvery)
		h.until(func() bool { return h.timing(`fanin_store_rows{table="tasks"}`) == 1 })
		h.noBackground()
		h.renamed("telemetry")
		h.onLoop(func(ctx context.Context) { h.s.sampleRows(ctx) })
		h.noBackground()
		h.wantTimings(map[string]float64{`fanin_store_rows{table="tasks"}`: 1, `fanin_store_row_errors_total`: 1})
		if got := h.logs.String(); !strings.Contains(got, "sched: store row counts unreadable") {
			t.Errorf("logs = %q, want the unreadable count", got)
		}
	})
}
