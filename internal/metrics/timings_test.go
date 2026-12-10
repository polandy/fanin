package metrics_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS OB-30
func TestTimingHistogramsOB30(t *testing.T) {
	for _, tc := range []struct {
		name      string
		observe   func(*metrics.Timings)
		metric    string
		below, at string
		sum       string
	}{
		{"gate_ci_wait", func(m *metrics.Timings) { m.CIWait(20 * time.Minute) }, "fanin_gate_ci_wait_seconds", "900", "1800", "1200"},
		{"review", func(m *metrics.Timings) { m.Review(150 * time.Second) }, "fanin_review_seconds", "120", "300", "150"},
		{"fix_rounds", func(m *metrics.Timings) { m.Merged(5*time.Hour, 2) }, "fanin_gate_fix_rounds", "1", "2", "2"},
		{"time_to_merge", func(m *metrics.Timings) { m.Merged(5*time.Hour, 2) }, "fanin_time_to_merge_seconds", "14400", "28800", "18000"},
		{"loop_step", func(m *metrics.Timings) { m.LoopStep(2 * time.Second) }, "fanin_loop_step_seconds", "1", "5", "2"},
		{"store_wait", func(m *metrics.Timings) { m.StoreWait(3 * time.Millisecond) }, "fanin_store_wait_seconds", "0.001", "0.005", "0.003"},
		{"task_state", func(m *metrics.Timings) { m.TaskStateLeft(model.TaskGating, 40*time.Minute) }, "fanin_task_state_seconds", "1800", "3600", "2400"},
	} {
		t.Run("OB-30_"+tc.name+"_observes_its_bucket", func(t *testing.T) {
			m := metrics.NewTimings()
			tc.observe(m)
			body := scrapeWith(t, openStore(t), metrics.WithTimings(m))
			labels := ""
			if tc.metric == "fanin_task_state_seconds" {
				labels = `state="gating",`
			}
			for _, want := range []string{
				"# TYPE " + tc.metric + " histogram",
				tc.metric + `_bucket{` + labels + `le="` + tc.below + `"} 0`,
				tc.metric + `_bucket{` + labels + `le="` + tc.at + `"} 1`,
				tc.metric + `_bucket{` + labels + `le="+Inf"} 1`,
				tc.metric + `_count` + braces(labels) + ` 1`,
				tc.metric + `_sum` + braces(labels) + ` ` + tc.sum,
			} {
				if !hasLine(body, want) {
					t.Errorf("metrics lack %q:\n%s", want, grepLines(body, tc.metric))
				}
			}
			if err := parseProm(body); err != nil {
				t.Errorf("metrics do not parse as Prometheus text: %v", err)
			}
		})
	}

	t.Run("OB-30_every_histogram_and_state_is_listed_at_zero_without_timings", func(t *testing.T) {
		body := scrapeWith(t, openStore(t))
		for _, name := range []string{"fanin_gate_ci_wait_seconds", "fanin_review_seconds", "fanin_gate_fix_rounds",
			"fanin_time_to_merge_seconds", "fanin_loop_step_seconds", "fanin_store_wait_seconds"} {
			if !hasLine(body, name+"_count 0") {
				t.Errorf("metrics lack %s_count 0:\n%s", name, grepLines(body, name))
			}
		}
		for _, s := range model.AllTaskStates {
			if want := `fanin_task_state_seconds_count{state="` + string(s) + `"} 0`; !hasLine(body, want) {
				t.Errorf("metrics lack %q", want)
			}
		}
		if err := parseProm(body); err != nil {
			t.Errorf("metrics do not parse as Prometheus text: %v", err)
		}
	})

	t.Run("OB-30_a_second_observation_adds_to_the_same_series", func(t *testing.T) {
		m := metrics.NewTimings()
		m.TaskStateLeft(model.TaskRunning, time.Minute)
		m.TaskStateLeft(model.TaskRunning, time.Hour)
		body := scrapeWith(t, openStore(t), metrics.WithTimings(m))
		for _, want := range []string{
			`fanin_task_state_seconds_bucket{state="running",le="60"} 1`,
			`fanin_task_state_seconds_bucket{state="running",le="3600"} 2`,
			`fanin_task_state_seconds_count{state="running"} 2`,
			`fanin_task_state_seconds_sum{state="running"} 3660`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, grepLines(body, "fanin_task_state_seconds"))
			}
		}
	})
}

// see SCENARIOS OB-36
func TestStoreRowsOB36(t *testing.T) {
	t.Run("OB-36_rows_are_absent_until_the_first_sample", func(t *testing.T) {
		body := scrapeWith(t, openStore(t), metrics.WithTimings(metrics.NewTimings()))
		if strings.Contains(body, "fanin_store_rows{") {
			t.Errorf("rows before any sample:\n%s", grepLines(body, "fanin_store_rows"))
		}
		if !hasLine(body, "fanin_store_row_errors_total 0") {
			t.Errorf("metrics lack fanin_store_row_errors_total 0:\n%s", body)
		}
	})

	t.Run("OB-36_a_failed_sample_keeps_the_previous_rows_and_counts_an_error", func(t *testing.T) {
		m := metrics.NewTimings()
		m.SampleRows(map[string]int64{"tasks": 3, "events": 40, "telemetry": 7, "runs": 2}, nil)
		m.SampleRows(nil, errors.New("database is locked"))
		body := scrapeWith(t, openStore(t), metrics.WithTimings(m))
		for _, want := range []string{
			"# TYPE fanin_store_rows gauge",
			`fanin_store_rows{table="events"} 40`,
			`fanin_store_rows{table="runs"} 2`,
			`fanin_store_rows{table="tasks"} 3`,
			`fanin_store_rows{table="telemetry"} 7`,
			"# TYPE fanin_store_row_errors_total counter",
			"fanin_store_row_errors_total 1",
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, grepLines(body, "fanin_store_row"))
			}
		}
		if err := parseProm(body); err != nil {
			t.Errorf("metrics do not parse as Prometheus text: %v", err)
		}
	})
}

// braces wraps labels without their trailing comma in braces; no labels is no braces.
func braces(labels string) string {
	if labels == "" {
		return ""
	}
	return "{" + strings.TrimSuffix(labels, ",") + "}"
}

func grepLines(body, prefix string) string {
	var out []string
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, prefix) || strings.HasPrefix(l, "# TYPE "+prefix) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
