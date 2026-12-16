package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// clockOf is the manual clock newStore gave the store.
func clockOf(s *Store) *clock.Manual { return s.clock.(*clock.Manual) }

var farFuture = t0.Add(10000 * 24 * time.Hour)

// farPrune prunes everything the rules allow.
var farPrune = EventPrune{Before: farFuture, DaemonBefore: farFuture, Tasks: EventPruneTasks, Daemon: EventPruneDaemon}

func hourly(t *testing.T, s *Store) []model.RollupRow {
	t.Helper()
	rows, err := s.StatsHourly(context.Background(), time.Time{}, farFuture)
	if err != nil {
		t.Fatalf("StatsHourly: %v", err)
	}
	return rows
}

func daily(t *testing.T, s *Store) []model.RollupRow {
	t.Helper()
	rows, err := s.StatsDaily(context.Background(), time.Time{}, farFuture)
	if err != nil {
		t.Fatalf("StatsDaily: %v", err)
	}
	return rows
}

// total adds up one metric over rows.
func total(rows []model.RollupRow, metric string) int64 {
	var n int64
	for _, r := range rows {
		if r.Metric == metric {
			n += r.Sum
		}
	}
	return n
}

// TestRollupSF14: see SCENARIOS SF-14. UpdateStats writes stats_hourly with the facts, an update without news and an
// update after news give the rows of a rebuild.
func TestRollupSF14(t *testing.T) {
	ctx := context.Background()
	s := statsRig(t)
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	first := hourly(t, s)
	if total(first, model.MetricFinished) != 1 || total(first, model.MetricZeroTouch) != 1 || total(first, model.MetricTokens) != 100 {
		t.Fatalf("rows = %+v; want one finished, one zero-touch and 100 tokens", first)
	}
	if total(first, model.MetricSlotBusy) == 0 {
		t.Errorf("rows = %+v; want slot busy seconds", first)
	}
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(first, hourly(t, s)); d != "" {
		t.Errorf("an update without news changed the rows (-first +second):\n%s", d)
	}
	createTasks(t, s, "t2")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: "t2", Model: "m", Phase: model.PhasePick,
			Label: "pick", TokenCount: model.TokenCount{Input: 40}}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t2", model.TaskRunning, ""); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: "t2"}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t2", model.TaskGating, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "t2", model.TaskDone, "")
	})
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	inc := hourly(t, s)
	if total(inc, model.MetricFinished) != 2 || total(inc, model.MetricTokens) != 140 {
		t.Fatalf("rows = %+v; want two finished and 140 tokens", inc)
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(inc, hourly(t, s)); d != "" {
		t.Errorf("rebuild differs from the incremental rows (-inc +rebuild):\n%s", d)
	}
}

// TestRollupSF15: see SCENARIOS SF-15. Hours older than 90 days are folded into stats_daily with the same sums and
// are neither kept hourly nor brought back by a rebuild; the slot hours go with them.
func TestRollupSF15(t *testing.T) {
	ctx := context.Background()
	s := statsRig(t)
	clk := clockOf(s)
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	before := hourly(t, s)
	clk.Advance(100 * 24 * time.Hour)
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	if rows := hourly(t, s); len(rows) != 0 {
		t.Errorf("hourly rows = %+v; want none older than 90 days", rows)
	}
	days := daily(t, s)
	for _, m := range []string{model.MetricFinished, model.MetricTokens, model.MetricSlotBusy} {
		if total(days, m) != total(before, m) || total(days, m) == 0 {
			t.Errorf("daily %s = %d, hourly was %d; want the same, not 0", m, total(days, m), total(before, m))
		}
	}
	for _, r := range days {
		if !r.Start.Equal(r.Start.Truncate(24 * time.Hour)) {
			t.Errorf("daily row %+v does not start at midnight UTC", r)
		}
	}
	if slots := slotRows(t, s); len(slots) != 0 {
		t.Errorf("slot_hourly = %+v; want none older than 90 days", slots)
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	if rows := hourly(t, s); len(rows) != 0 {
		t.Errorf("rebuild brought back hourly rows %+v", rows)
	}
	if d := cmp.Diff(days, daily(t, s)); d != "" {
		t.Errorf("rebuild changed the daily rows (-before +after):\n%s", d)
	}
}

// TestRollupSF16: see SCENARIOS SF-16. Facts of a task that ended over 400 days ago are deleted, stay deleted after
// a rebuild, and their daily sums stay.
func TestRollupSF16(t *testing.T) {
	ctx := context.Background()
	s := statsRig(t)
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	clockOf(s).Advance(401 * 24 * time.Hour)
	for _, step := range []string{"update", "rebuild"} {
		var err error
		if step == "update" {
			_, err = s.UpdateStats(ctx)
		} else {
			_, err = s.RebuildStats(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.TaskFacts(ctx, "t1"); err != nil || ok {
			t.Errorf("after %s TaskFacts = %v, %v; want no row", step, ok, err)
		}
		if rf, err := s.RunFacts(ctx, "t1"); err != nil || len(rf) != 0 {
			t.Errorf("after %s RunFacts = %v, %v; want none", step, rf, err)
		}
		if n := total(daily(t, s), model.MetricFinished); n != 1 {
			t.Errorf("after %s daily finished = %d; want 1", step, n)
		}
	}
}

// TestRollupSF17: see SCENARIOS SF-17. PruneEvents never deletes an event past the watermark, before the first
// update, of an open task or of a capacity change.
func TestRollupSF17(t *testing.T) {
	ctx := context.Background()
	s := statsRig(t)
	count := func() int {
		evs, err := s.EventsAfter(ctx, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	all := count()
	if n, err := s.PruneEvents(ctx, farPrune); err != nil || n != (EventsPruned{}) || count() != all {
		t.Fatalf("PruneEvents before the first update = %+v, %v, %d events left of %d; want none pruned", n, err, count(), all)
	}
	if _, err := s.RecordCapacity(ctx, []model.HostCapacity{{Host: "h1", Slots: 1, Reachable: true}}); err != nil {
		t.Fatal(err)
	}
	createTasks(t, s, "open")
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: "t1"})
		return err
	})
	late := count()
	if n, err := s.PruneEvents(ctx, farPrune); err != nil || n != (EventsPruned{}) || count() != late {
		t.Fatalf("PruneEvents with an event past the watermark = %+v, %v, %d events left of %d; want none pruned", n, err, count(), late)
	}
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	last, _, err := s.StatsState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.PruneEvents(ctx, farPrune)
	if err != nil || n.Tasks == 0 {
		t.Fatalf("PruneEvents = %+v, %v; want the events of the finished task pruned", n, err)
	}
	evs, err := s.EventsAfter(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var sawCapacity, sawOpen bool
	for _, ev := range evs {
		if ev.TaskID == "t1" && ev.Seq <= last {
			t.Errorf("event %+v of the finished task is left below the watermark %d", ev, last)
		}
		sawCapacity = sawCapacity || ev.Type == model.EventCapacityChanged
		sawOpen = sawOpen || ev.TaskID == "open"
	}
	if !sawCapacity || !sawOpen {
		t.Errorf("events = %+v; want the capacity change and the open task kept", evs)
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatalf("RebuildStats after pruning: %v", err)
	}
	if tf, ok, err := s.TaskFacts(ctx, "t1"); err != nil || !ok || tf.Outcome != model.OutcomeMerged {
		t.Errorf("facts of the pruned task = %+v, %v, %v; want them kept", tf, ok, err)
	}
}

// TestRollupSF14Failures: see SCENARIOS SF-14 to SF-17. A missing table or a closed store is an error, never an
// empty answer, and a failed update leaves the facts it was writing as they were.
func TestRollupSF14Failures(t *testing.T) {
	ctx := context.Background()
	for _, table := range strings.Fields("stats_hourly stats_daily slot_hourly task_facts token_usage stats_state events") {
		for _, age := range []time.Duration{0, 100 * 24 * time.Hour} {
			if table == "stats_daily" && age == 0 {
				continue // only the compaction touches the daily rows
			}
			t.Run("SF-15_without_"+table+"_after_"+age.String()+"_the_update_fails", func(t *testing.T) {
				s := statsRig(t)
				if _, err := s.UpdateStats(ctx); err != nil {
					t.Fatal(err)
				}
				clockOf(s).Advance(age)
				if _, err := s.db.ExecContext(ctx, `ALTER TABLE `+table+` RENAME TO `+table+`_gone`); err != nil {
					t.Fatalf("rename %s: %v", table, err)
				}
				if _, err := s.RebuildStats(ctx); err == nil {
					t.Errorf("RebuildStats without %s = nil, want an error", table)
				}
				if slices.Contains(strings.Fields("events stats_state"), table) {
					if n, err := s.PruneEvents(ctx, farPrune); err == nil {
						t.Errorf("PruneEvents without %s = %+v, nil; want an error", table, n)
					}
				}
			})
		}
	}
	t.Run("SF-16_without_run_facts_the_old_facts_cannot_be_deleted", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		clockOf(s).Advance(401 * 24 * time.Hour)
		if _, err := s.db.ExecContext(ctx, `ALTER TABLE run_facts RENAME TO run_facts_gone`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); err == nil {
			t.Error("UpdateStats without run_facts = nil, want an error")
		}
	})
	t.Run("SF-14_the_readers_fail_on_a_closed_store", func(t *testing.T) {
		s := statsRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.StatsHourly(ctx, time.Time{}, farFuture); err == nil {
			t.Error("StatsHourly on a closed store = nil, want an error")
		}
		if _, err := s.StatsDaily(ctx, time.Time{}, farFuture); err == nil {
			t.Error("StatsDaily on a closed store = nil, want an error")
		}
		if _, err := s.PruneEvents(ctx, farPrune); err == nil {
			t.Error("PruneEvents on a closed store = nil, want an error")
		}
	})
}
