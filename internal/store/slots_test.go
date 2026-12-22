package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// slotRig books a run on h1 over an hour boundary and a capacity change in the middle of it.
func slotRig(t *testing.T) (*Store, func(time.Duration)) {
	t.Helper()
	s, clk := newStore(t)
	ctx := context.Background()
	if _, err := s.RecordCapacity(ctx, []model.HostCapacity{{Host: "h1", Slots: 2, Reachable: true}}); err != nil {
		t.Fatalf("RecordCapacity: %v", err)
	}
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: statsRunID, TaskID: "t1", Number: 1, Worker: model.Worker{Host: "h1"}})
	})
	return s, clk.Advance
}

func slotRows(t *testing.T, s *Store) []model.SlotHour {
	t.Helper()
	rows, err := s.SlotHourly(context.Background(), time.Time{}, t0.Add(100*24*time.Hour))
	if err != nil {
		t.Fatalf("SlotHourly: %v", err)
	}
	return rows
}

// TestSlotHourlySF11: see SCENARIOS SF-11. UpdateStats writes busy and available slot-seconds per hour and host, the next update
// extends the open hour, and a rebuild gives the same rows.
func TestSlotHourlySF11(t *testing.T) {
	ctx := context.Background()
	s, advance := slotRig(t)
	advance(10 * time.Minute)
	if _, err := s.RecordCapacity(ctx, []model.HostCapacity{{Host: "h1", Slots: 4, Reachable: true}}); err != nil {
		t.Fatal(err)
	}
	advance(2 * time.Hour)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskState(ctx, "t1", model.TaskGating, "")
	})
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatalf("UpdateStats: %v", err)
	}
	first := slotRows(t, s)
	if len(first) != 3 {
		t.Fatalf("rows = %+v; want the hours t0 to t0+2h", first)
	}
	const toBoundary = 3600 - 6*60 - 7
	want := model.SlotHour{Hour: t0.Truncate(time.Hour), Host: "h1", Busy: toBoundary, Available: 600*2 + (toBoundary-600)*4,
		Peak: 1}
	if d := cmp.Diff(want, first[0]); d != "" {
		t.Errorf("first hour (-want +got):\n%s", d)
	}
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(first, slotRows(t, s)); d != "" {
		t.Errorf("second update changed the rows (-first +second):\n%s", d)
	}
	advance(30 * time.Minute)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: "t1"})
		return err
	})
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	inc := slotRows(t, s)
	if len(inc) != len(first) || inc[len(inc)-1].Available <= first[len(first)-1].Available {
		t.Errorf("the open hour did not grow: %+v then %+v", first, inc)
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(inc, slotRows(t, s)); d != "" {
		t.Errorf("rebuild differs from the incremental rows (-inc +rebuild):\n%s", d)
	}
}

// TestRecordCapacitySF12: see SCENARIOS SF-12. an event is appended only for a host whose slots or reachability differ from its last
// event; an invalid host entry is an error and appends nothing.
func TestRecordCapacitySF12(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	h1 := model.HostCapacity{Host: "h1", Slots: 2, Reachable: true}
	n, err := s.RecordCapacity(ctx, []model.HostCapacity{h1})
	if err != nil || n != 1 {
		t.Fatalf("first RecordCapacity = %d, %v; want 1", n, err)
	}
	if n, err = s.RecordCapacity(ctx, []model.HostCapacity{h1}); err != nil || n != 0 {
		t.Errorf("unchanged RecordCapacity = %d, %v; want 0", n, err)
	}
	h1.Reachable = false
	h2 := model.HostCapacity{Host: "h2", Slots: 0, Reachable: true}
	if n, err = s.RecordCapacity(ctx, []model.HostCapacity{h1, h2}); err != nil || n != 2 {
		t.Errorf("changed RecordCapacity = %d, %v; want 2", n, err)
	}
	evs, err := s.EventsAfter(ctx, 0, 10)
	if err != nil || len(evs) != 3 || evs[2].Type != model.EventCapacityChanged || evs[1].Attrs[model.AttrReachable] != "false" {
		t.Errorf("events = %+v, %v", evs, err)
	}
	if _, err = s.RecordCapacity(ctx, []model.HostCapacity{{Host: "", Slots: 1}}); err == nil {
		t.Error("RecordCapacity(empty host) = nil, want an error")
	}
}

// TestSlotHourlySF11BackdatedAndFailures: see SCENARIOS SF-11. A capacity event that carries an earlier time than
// the horizon and a run that started before the last event still give the rebuild's rows, and unreadable input is
// an error.
func TestSlotHourlySF11BackdatedAndFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-11_backdated_capacity_and_early_run_equal_a_rebuild", func(t *testing.T) {
		s, advance := slotRig(t)
		advance(3 * time.Hour)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventCapacityChanged, At: t0.Add(30 * time.Minute),
				Attrs: model.Attrs{model.AttrHost: "h1", model.AttrSlots: "8", model.AttrReachable: "true"}})
			return err
		})
		createTasks(t, s, "t2")
		advance(time.Minute)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "t2", model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.CreateRun(ctx, model.Run{ID: "t2-1", TaskID: "t2", Number: 1, Worker: model.Worker{Host: "h2"}})
		})
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		inc := slotRows(t, s)
		if _, err := s.RebuildStats(ctx); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff(inc, slotRows(t, s)); d != "" {
			t.Errorf("incremental differs from rebuild (-inc +rebuild):\n%s", d)
		}
	})
	t.Run("SF-11_corrupt_capacity_event_is_an_error", func(t *testing.T) {
		s, _ := slotRig(t)
		if _, err := s.db.ExecContext(ctx, `UPDATE events SET attrs = '{"host":"h1","slots":"x"}' WHERE type_id = (SELECT id FROM event_types WHERE name = 'capacity_changed')`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); err == nil {
			t.Error("UpdateStats with an unreadable capacity event = nil, want an error")
		}
	})
	t.Run("SF-11_closed_store_is_an_error", func(t *testing.T) {
		s, _ := slotRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordCapacity(ctx, []model.HostCapacity{{Host: "h1", Slots: 1}}); err == nil {
			t.Error("RecordCapacity on a closed store = nil, want an error")
		}
		if _, err := s.SlotHourly(ctx, time.Time{}, t0); err == nil {
			t.Error("SlotHourly on a closed store = nil, want an error")
		}
	})
}

// TestSlotSpansSF32: see SCENARIOS SF-32 and SF-33. A gating and an owner-waiting run add no busy time, the class
// hours split fresh from gate-return time, and a rebuild gives the same rows as the incremental updates.
func TestSlotSpansSF32(t *testing.T) {
	ctx := context.Background()
	s, advance := slotRig(t)
	hour := t0.Truncate(time.Hour)
	steps := []struct {
		wait time.Duration
		to   model.TaskState
	}{
		{10 * time.Minute, model.TaskGating},
		{20 * time.Minute, model.TaskRunning},
		{5 * time.Minute, model.TaskNeedsOwner},
		{15 * time.Minute, model.TaskRunning},
		{3 * time.Minute, model.TaskGating},
	}
	for _, st := range steps {
		advance(st.wait)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "t1", st.to, "") })
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatalf("UpdateStats: %v", err)
		}
	}
	read := func() ([]model.SlotHour, []model.ClassHour) {
		cls, err := s.SlotClassHourly(ctx, time.Time{}, t0.Add(24*time.Hour))
		if err != nil {
			t.Fatalf("SlotClassHourly: %v", err)
		}
		return slotRows(t, s), cls
	}
	hosts, classes := read()
	held := int64((10 + 5 + 3) * 60)
	var busy int64
	for _, h := range hosts {
		busy += h.Busy
	}
	if busy != held {
		t.Errorf("busy seconds = %d, want %d (only the running stretches): %+v", busy, held, hosts)
	}
	byClass := map[model.SlotClass]int64{}
	for _, c := range classes {
		if c.Project != project {
			t.Errorf("class hour of project %q, want %q", c.Project, project)
		}
		byClass[c.Class] += c.Busy
	}
	if d := cmp.Diff(map[model.SlotClass]int64{model.ClassFresh: 600, model.ClassGateReturn: 8 * 60}, byClass); d != "" {
		t.Errorf("held seconds by class (-want +got):\n%s", d)
	}
	if hosts[0].Hour != hour || hosts[0].Peak != 1 {
		t.Errorf("first hour = %+v, want hour %v with peak 1", hosts[0], hour)
	}
	facts, _, err := s.TaskFacts(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	rh, rc := read()
	if d := cmp.Diff([]any{hosts, classes}, []any{rh, rc}); d != "" {
		t.Errorf("rebuild differs from the incremental rows (-inc +rebuild):\n%s", d)
	}
	rebuilt, _, err := s.TaskFacts(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(facts, rebuilt); d != "" {
		t.Errorf("rebuild differs from the incremental facts (-inc +rebuild):\n%s", d)
	}
	if facts.WorkingSeconds != held || facts.GatingSeconds != 20*60 {
		t.Errorf("working, gating = %d, %d; want %d, %d", facts.WorkingSeconds, facts.GatingSeconds, held, 20*60)
	}
}

// TestSlotSpansSF32Failures: see SCENARIOS SF-32 and SF-33. An unreadable or unwritable slot span or class hour
// table fails the update and names what it could not touch.
func TestSlotSpansSF32Failures(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ name, sql, want string }{
		{"no_slot_spans", `DROP TABLE slot_spans`, "slot_spans"},
		{"unwritable_slot_spans", `CREATE TRIGGER deny BEFORE INSERT ON slot_spans BEGIN SELECT RAISE(FAIL, 'denied'); END`,
			"write the slot span"},
		{"no_slot_class_hourly", `DROP TABLE slot_class_hourly`, "slot_class_hourly"},
		{"no_slot_hourly", `DROP TABLE slot_hourly`, "the slot_hourly rows"},
	} {
		t.Run("SF-32_"+tc.name, func(t *testing.T) {
			s, advance := slotRig(t)
			advance(time.Hour)
			if _, err := s.db.ExecContext(ctx, tc.sql); err != nil {
				t.Fatal(err)
			}
			if _, err := s.UpdateStats(ctx); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("UpdateStats with %s = %v; want an error naming %q", tc.name, err, tc.want)
			}
		})
	}
	t.Run("SF-32_unreadable_slot_spans_on_a_capacity_change", func(t *testing.T) {
		s, advance := slotRig(t)
		advance(time.Hour)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordCapacity(ctx, []model.HostCapacity{{Host: "h1", Slots: 3, Reachable: true}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `DROP TABLE slot_spans`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); err == nil || !strings.Contains(err.Error(), "read the slot spans") {
			t.Errorf("UpdateStats without slot_spans = %v; want an error naming the slot spans", err)
		}
	})
	for _, tc := range []struct{ drop, want string }{
		{"slot_class_hourly", "compacted rows of slot_class_hourly"},
		{"slot_spans", "old slot spans"},
	} {
		t.Run("SF-32_compaction_without_"+tc.drop, func(t *testing.T) {
			s, _ := slotRig(t)
			if _, err := s.db.ExecContext(ctx, `DROP TABLE `+tc.drop); err != nil {
				t.Fatal(err)
			}
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := compactStats(ctx, tx, t0, t0); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("compactStats without %s = %v; want an error naming %q", tc.drop, err, tc.want)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("SF-33_closed_store_is_an_error", func(t *testing.T) {
		s, _ := slotRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SlotClassHourly(ctx, time.Time{}, t0); err == nil {
			t.Error("SlotClassHourly on a closed store = nil, want an error")
		}
	})
}

const hostBackfillMigration = "0112"

// TestRunHostBackfillSF63 covers SCENARIOS SF-63: the migration gives old runs without a host the local host, once.
func TestRunHostBackfillSF63(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, hostBackfillMigration))
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	createTasks(t, old, "t1", "t2")
	mustTx(t, old, func(ctx context.Context, tx *Tx) error {
		for _, r := range []model.Run{{ID: "t1-1", TaskID: "t1", Number: 1, State: model.RunSucceeded},
			{ID: "t2-1", TaskID: "t2", Number: 1, State: model.RunSucceeded, Worker: model.Worker{Host: "far"}}} {
			if err := tx.CreateRun(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	for _, q := range []string{
		`INSERT INTO run_facts (run_id, task_id, project, host, model, started_at, ended_at, state, implementation_tokens,
			fix_tokens, nudge_tokens, billable_tokens, usd_eq, facts_version) VALUES
			('t1-1', 't1', 'alpha', '', '', 1, 2, 'succeeded', 0, 0, 0, 0, NULL, 7)`,
		`INSERT INTO slot_spans (run_id, task_id, project, host, class, started_at, ended_at) VALUES
			('t1-1', 't1', 'alpha', '', 'fresh', 1, 2)`,
	} {
		if _, err := old.db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SF-63_the_migration_fills_old_rows", "SF-63_a_second_open_changes_nothing"} {
		t.Run(name, func(t *testing.T) {
			s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
			if err != nil {
				t.Fatalf("open with the migration: %v", err)
			}
			t.Cleanup(func() {
				if err := s.Close(); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			got := map[string]string{}
			for _, table := range []string{"runs", "run_facts", "slot_spans"} {
				col := "run_id"
				if table == "runs" {
					col = "id"
				}
				rows, err := s.db.QueryContext(ctx, `SELECT `+col+`, host FROM `+table)
				if err != nil {
					t.Fatal(err)
				}
				for rows.Next() {
					var id, host string
					if err := rows.Scan(&id, &host); err != nil {
						t.Fatal(err)
					}
					got[table+"/"+id] = host
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
			}
			want := map[string]string{"runs/t1-1": config.HostLocal, "runs/t2-1": "far",
				"run_facts/t1-1": config.HostLocal, "slot_spans/t1-1": config.HostLocal}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("hosts (-want +got):\n%s", diff)
			}
		})
	}
}

// TestSlotReadFailureSF63 covers SCENARIOS SF-63: a slot read that fails is an error, never a zero.
func TestSlotReadFailureSF63(t *testing.T) {
	s, _ := slotRig(t)
	if _, err := s.db.ExecContext(context.Background(), `DROP TABLE slot_hourly`); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.SlotHourly(context.Background(), time.Time{}, t0.Add(time.Hour)); err == nil {
		t.Errorf("SlotHourly without its table = %v, want an error", rows)
	}
}
