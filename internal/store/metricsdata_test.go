package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// metricsTables are the tables MetricsData reads; dropping one must fail the read.
var metricsTables = []string{"run_facts", metricsEvents, ciRunsTable, ciRevertsTable, "slot_hourly", metricsStatsState, "runs"}

const (
	metricsEvents     = "events"
	metricsStatsState = "stats_state"
)

func TestMetricsData(t *testing.T) {
	t.Run("OB-22_reads_facts_capacity_queue_and_ci_counts", func(t *testing.T) {
		ctx := context.Background()
		s := statsRig(t)
		if _, err := s.RecordCapacity(ctx, []model.HostCapacity{
			{Host: "h1", Slots: 2, Reachable: true}, {Host: "h2", Slots: 3, Reachable: false}}); err != nil {
			t.Fatalf("RecordCapacity: %v", err)
		}
		createTasks(t, s, "t2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			real := model.Attrs{model.AttrKind: string(model.QuestionReal)}
			for _, typ := range []model.EventType{model.EventQuestionAsked, model.EventQuestionAnswered} {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: project, TaskID: "t1", Attrs: real}); err != nil {
					return err
				}
			}
			return tx.CreateRun(ctx, model.Run{ID: "t2-1", TaskID: "t2", Number: 1, Worker: model.Worker{Host: "h1"}})
		})
		observe(t, s, "h1", ciTitle, ciRun(ciCheck, "h1", model.CIConclusionFailure, t0.Add(time.Hour)),
			ciRun(ciCheck, "h1", model.CIConclusionSuccess, t0.Add(2*time.Hour)))
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatalf("UpdateStats: %v", err)
		}
		d, err := s.MetricsData(ctx)
		if err != nil {
			t.Fatalf("MetricsData: %v", err)
		}
		if diff := cmp.Diff(map[string]int{"h1": 2, "h2": 0}, d.Capacity); diff != "" {
			t.Errorf("capacity (-want +got):\n%s", diff)
		}
		if d.OldestQueued.IsZero() {
			t.Errorf("oldest queued is zero, want the creation time of t2")
		}
		if len(d.Tasks) != 2 || len(d.Runs) != 2 {
			t.Errorf("rows = %d tasks, %d runs, want 2 and 2", len(d.Tasks), len(d.Runs))
		}
		if len(d.QuestionWaits) != 1 {
			t.Errorf("question waits = %v, want one", d.QuestionWaits)
		}
		var ci int
		for _, c := range d.CIRuns {
			ci += c.N
		}
		if ci != 2 {
			t.Errorf("CI runs = %d, want 2 (%v)", ci, d.CIRuns)
		}
	})
	t.Run("SF-85_a_live_run_without_host_is_busy_on_local", func(t *testing.T) {
		ctx := context.Background()
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: statsRunID, TaskID: "t1", Number: 1})
		})
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatalf("UpdateStats: %v", err)
		}
		d, err := s.MetricsData(ctx)
		if err != nil {
			t.Fatalf("MetricsData: %v", err)
		}
		if diff := cmp.Diff(map[string]int{model.LocalHost: 1}, d.SlotsBusy); diff != "" {
			t.Errorf("busy slots (-want +got):\n%s", diff)
		}
	})
	t.Run("OB-48_only_a_run_that_holds_a_slot_is_busy", func(t *testing.T) {
		ctx := context.Background()
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, r := range []struct {
				id   string
				task model.TaskState
				run  model.RunState
				host string
			}{
				{"working", model.TaskRunning, model.RunWorking, hostA},
				{"starting", model.TaskRunning, model.RunStarting, hostA},
				{"stalled", model.TaskRunning, model.RunStalled, hostB},
				{"gating", model.TaskGating, model.RunWorking, hostA},
				{"merging", model.TaskPostMerge, model.RunWorking, hostA},
				{"paused", model.TaskPaused, model.RunWorking, hostA},
				{"waiting", model.TaskNeedsOwner, model.RunWorking, hostB},
				{"reported", model.TaskRunning, model.RunReported, hostA},
			} {
				k := task(r.id)
				k.State = r.task
				if err := tx.CreateTask(ctx, k); err != nil {
					return err
				}
				if err := tx.CreateRun(ctx, model.Run{ID: model.RunID(r.id + "-1"), TaskID: k.ID, Number: 1, State: r.run,
					StartedAt: t0, Worker: model.Worker{Host: r.host}}); err != nil {
					return err
				}
			}
			return nil
		})
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatalf("UpdateStats: %v", err)
		}
		d, err := s.MetricsData(ctx)
		if err != nil {
			t.Fatalf("MetricsData: %v", err)
		}
		if diff := cmp.Diff(map[string]int{hostA: 2, hostB: 1}, d.SlotsBusy); diff != "" {
			t.Errorf("busy slots (-want +got):\n%s", diff)
		}
	})
	t.Run("OB-22_an_empty_store_gives_empty_data", func(t *testing.T) {
		s, _ := newStore(t)
		d, err := s.MetricsData(context.Background())
		if err != nil {
			t.Fatalf("MetricsData: %v", err)
		}
		if len(d.Tasks) != 0 || len(d.Capacity) != 0 || !d.OldestQueued.IsZero() {
			t.Errorf("data = %+v, want empty", d)
		}
	})
	for _, table := range metricsTables {
		t.Run("OB-22_a_missing_"+table+"_is_an_error", func(t *testing.T) {
			s := statsRig(t)
			if _, err := s.db.Exec("DROP TABLE " + table); err != nil {
				t.Fatalf("drop %s: %v", table, err)
			}
			if _, err := s.MetricsData(context.Background()); err == nil {
				t.Errorf("MetricsData without %s = nil, want an error", table)
			}
		})
	}
}
