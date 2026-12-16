package metrics_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func scrapeWith(t *testing.T, src metrics.Source, opts ...metrics.Option) string {
	t.Helper()
	rec := newRecorder()
	metrics.Handler(src, nil, opts...).ServeHTTP(rec, newGet())
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// see SCENARIOS OB-11
func TestStallMetrics(t *testing.T) {
	t.Run("OB-11_every_value_is_listed_and_zero_without_a_loop", func(t *testing.T) {
		body := scrapeWith(t, openStore(t))
		for _, want := range []string{
			`fanin_tasks_without_driver 0`,
			`fanin_nudges_avoided_total 0`,
			`fanin_reconcile_deferrals_total 0`,
			`fanin_oldest_gate_episode_seconds 0`,
			`fanin_reconcile_repairs_total{project=""} 0`,
			`fanin_late_reports_total{project=""} 0`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})

	t.Run("OB-11_repairs_and_late_reports_come_from_their_events", func(t *testing.T) {
		st := openStore(t)
		transition(t, st, func(ctx context.Context, tx *store.Tx) error {
			for _, typ := range []model.EventType{model.EventReconciled, model.EventReconciled, model.EventLateResult} {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha}); err != nil {
					return err
				}
			}
			return nil
		})
		body := scrapeWith(t, st)
		for _, want := range []string{
			`fanin_reconcile_repairs_total{project="alpha"} 2`,
			`fanin_late_reports_total{project="alpha"} 1`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})

	t.Run("MG-22_merge_retries_are_counted_per_reason", func(t *testing.T) {
		loop := &metrics.Loop{}
		loop.MergeRetry(string(model.RetryMergeLease))
		loop.MergeRetry(string(model.RetryMergeLease))
		loop.MergeRetry(string(model.RetryStoreError))
		body := scrapeWith(t, openStore(t), metrics.WithLoop(loop, clock.NewManual(time.Time{})))
		for _, want := range []string{
			`fanin_merge_retries_total{reason="merge_lease"} 2`,
			`fanin_merge_retries_total{reason="store_error"} 1`,
			`fanin_merge_retries_total{reason="pre_go_lease"} 0`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})

	t.Run("AW-61_token_over_budget_is_counted_per_level", func(t *testing.T) {
		loop := &metrics.Loop{}
		loop.TokenOverBudget(model.BudgetLevel3x.Name)
		loop.TokenOverBudget(model.BudgetLevel3x.Name)
		loop.TokenOverBudget(model.BudgetLevel6x.Name)
		body := scrapeWith(t, openStore(t), metrics.WithLoop(loop, clock.NewManual(time.Time{})))
		for _, want := range []string{
			`fanin_token_over_budget_total{level="3x"} 2`,
			`fanin_token_over_budget_total{level="6x"} 1`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})

	t.Run("OB-11_the_loop_values_and_the_gate_age_at_scrape_time", func(t *testing.T) {
		t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
		clk := clock.NewManual(t0)
		loop := &metrics.Loop{}
		loop.SetNoDriver(3)
		loop.NudgeAvoided()
		loop.NudgeAvoided()
		loop.SetStalled(2)
		loop.StallAlarm()
		loop.PhaseViolation()
		loop.SetOldestGate(t0.Add(-90*time.Second), true)
		body := scrapeWith(t, openStore(t), metrics.WithLoop(loop, clk))
		for _, want := range []string{
			`fanin_tasks_without_driver 3`,
			`fanin_nudges_avoided_total 2`,
			`fanin_stalled_projects 2`,
			`fanin_stall_alarms_total 1`,
			`fanin_phase_violations_total 1`, // RP-47
			`fanin_oldest_gate_episode_seconds 90`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
		loop.SetOldestGate(time.Time{}, false)
		if body := scrapeWith(t, openStore(t), metrics.WithLoop(loop, clk)); !hasLine(body, `fanin_oldest_gate_episode_seconds 0`) {
			t.Errorf("no gate episode left, metrics:\n%s", body)
		}
	})

	t.Run("OB-11_a_nil_loop_takes_every_call", func(t *testing.T) {
		var loop *metrics.Loop
		loop.SetNoDriver(1)
		loop.NudgeAvoided()
		loop.SetStalled(1)
		loop.StallAlarm()
		loop.PhaseViolation()
		loop.SetOldestGate(time.Now(), true)
		if n := loop.PhaseViolations(); n != 0 {
			t.Errorf("phase violations of a nil loop = %d, want 0", n)
		}
	})
}
