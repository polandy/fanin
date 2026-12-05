package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

const (
	time1m     = time.Minute
	statsRunID = "t1-1"
	// statsLedgerTable is the ledger the facts read.
	statsLedgerTable = "token_usage"
)

// statsRig books one merged task with a run, a nudge and ledger rows.
func statsRig(t *testing.T) *Store {
	t.Helper()
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	clk.Advance(time1m)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: statsRunID, TaskID: "t1", Number: 1, Worker: model.Worker{Host: "h1"}})
	})
	clk.Advance(time1m)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: "t1", RunID: statsRunID,
			Model: "m", Phase: model.PhaseImplementation, Label: "impl", TokenCount: model.TokenCount{Input: 100}}); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: "t1", RunID: statsRunID})
		if err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t1", model.TaskGating, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "t1", model.TaskDone, "")
	})
	return s
}

func factsOf(t *testing.T, s *Store) (stats.TaskFacts, []stats.RunFacts) {
	t.Helper()
	ctx := context.Background()
	tf, ok, err := s.TaskFacts(ctx, "t1")
	if err != nil || !ok {
		t.Fatalf("TaskFacts = %v, %v, %v; want a row", tf, ok, err)
	}
	rf, err := s.RunFacts(ctx, "t1")
	if err != nil {
		t.Fatalf("RunFacts: %v", err)
	}
	return tf, rf
}

// TestUpdateStats covers SCENARIOS SF-5.
func TestUpdateStats(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-5_update_derives_facts_and_moves_the_watermark", func(t *testing.T) {
		s := statsRig(t)
		res, err := s.UpdateStats(ctx)
		if err != nil || res.Tasks != 1 || res.Runs != 1 {
			t.Fatalf("UpdateStats = %+v, %v; want 1 task, 1 run", res, err)
		}
		tf, rf := factsOf(t, s)
		if tf.Outcome != stats.OutcomeMerged || tf.Runs != 1 || tf.BillableTokens != 100 || tf.Version != stats.FactsVersion {
			t.Errorf("task facts = %+v", tf)
		}
		if len(rf) != 1 || rf[0].Host != "h1" || rf[0].Model != "m" || rf[0].Implementation != 100 {
			t.Errorf("run facts = %+v", rf)
		}
		last, err := s.LastEventSeq(ctx)
		seq, ver, serr := s.StatsState(ctx)
		if err != nil || serr != nil || seq != last || ver != stats.FactsVersion {
			t.Errorf("StatsState = %d, %d, %v; want %d, %d", seq, ver, serr, last, stats.FactsVersion)
		}
		again, err := s.UpdateStats(ctx)
		if err != nil || again.Tasks != 0 {
			t.Errorf("second UpdateStats = %+v, %v; want nothing to do", again, err)
		}
	})
	t.Run("SF-5_tokens_booked_after_the_last_event_reach_the_facts", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: "t1", RunID: statsRunID,
				Model: "m", Phase: model.PhaseImplementation, Label: "impl", TokenCount: model.TokenCount{Input: 50}})
		})
		res, err := s.UpdateStats(ctx)
		if err != nil || res.Tasks != 1 {
			t.Fatalf("UpdateStats = %+v, %v; want the task of the booked row", res, err)
		}
		tf, rf := factsOf(t, s)
		if tf.BillableTokens != 150 || len(rf) != 1 || rf[0].Implementation != 150 {
			t.Errorf("facts after late tokens = %+v %+v; want 150 billable", tf, rf)
		}
		if again, err := s.UpdateStats(ctx); err != nil || again.Tasks != 0 {
			t.Errorf("second UpdateStats = %+v, %v; want nothing to do", again, err)
		}
	})
	t.Run("SF-5_crash_between_event_and_watermark_derives_the_same_rows", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		wantT, wantR := factsOf(t, s)
		if _, err := s.db.ExecContext(ctx, `UPDATE stats_state SET last_seq = 0`); err != nil {
			t.Fatal(err)
		}
		res, err := s.UpdateStats(ctx)
		if err != nil || res.Tasks != 1 {
			t.Fatalf("UpdateStats after a rewound watermark = %+v, %v", res, err)
		}
		gotT, gotR := factsOf(t, s)
		if diff := cmp.Diff([]any{wantT, wantR}, []any{gotT, gotR}); diff != "" {
			t.Errorf("facts after redo (-want +got):\n%s", diff)
		}
	})
	t.Run("SF-5_a_failed_update_leaves_facts_and_watermark", func(t *testing.T) {
		s := statsRig(t)
		boom := errors.New("boom")
		if _, err := s.updateStats(ctx, func() error { return boom }); !errors.Is(err, boom) {
			t.Fatalf("updateStats = %v, want boom", err)
		}
		seq, _, _ := s.StatsState(ctx)
		_, ok, err := s.TaskFacts(ctx, "t1")
		if seq != 0 || ok || err != nil {
			t.Errorf("after a failed update: watermark %d, facts %v, %v; want 0, none", seq, ok, err)
		}
	})
	t.Run("SF-5_an_unreadable_event_is_an_error", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO events (type, project, task_id, run_id, at, detail, from_state,
			to_state, actor, attrs) VALUES ('merged', ?, 't1', '', 1, '', '', '', '', '{"nope":"x"}')`, project); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); !errors.Is(err, ErrCorrupt) {
			t.Errorf("UpdateStats = %v, want ErrCorrupt", err)
		}
		if seq, _, _ := s.StatsState(ctx); seq != 0 {
			t.Errorf("watermark = %d after a failed update, want 0", seq)
		}
	})
	t.Run("SF-5_a_closed_store_is_an_error", func(t *testing.T) {
		s := statsRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); err == nil {
			t.Error("UpdateStats on a closed store = nil, want an error")
		}
	})
}

// TestRebuildStats covers SCENARIOS SF-6.
func TestRebuildStats(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-6_rebuild_equals_the_incremental_facts", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		wantT, wantR := factsOf(t, s)
		res, err := s.RebuildStats(ctx)
		if err != nil || res.Tasks != 1 || res.Runs != 1 {
			t.Fatalf("RebuildStats = %+v, %v", res, err)
		}
		gotT, gotR := factsOf(t, s)
		if diff := cmp.Diff([]any{wantT, wantR}, []any{gotT, gotR}); diff != "" {
			t.Errorf("rebuilt facts (-incremental +rebuilt):\n%s", diff)
		}
	})
	t.Run("SF-6_rebuild_keeps_facts_without_events", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM events WHERE task_id = 't1'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RebuildStats(ctx); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.TaskFacts(ctx, "t1"); err != nil || !ok {
			t.Errorf("TaskFacts after the events are gone = %v, %v; want the row kept", ok, err)
		}
	})
	t.Run("SF-6_update_rebuilds_on_a_new_facts_version", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE stats_state SET facts_version = 0;
			UPDATE task_facts SET runs = 9`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		tf, _ := factsOf(t, s)
		if _, ver, _ := s.StatsState(ctx); ver != stats.FactsVersion || tf.Runs != 1 {
			t.Errorf("after the update: version %d, runs %d; want %d, 1", ver, tf.Runs, stats.FactsVersion)
		}
	})
	t.Run("SF-6_update_does_not_rebuild_at_the_current_version", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE task_facts SET runs = 9`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		if tf, _ := factsOf(t, s); tf.Runs != 9 {
			t.Errorf("runs = %d, want 9: the current version is not rebuilt", tf.Runs)
		}
	})
	t.Run("SF-6_a_closed_store_is_an_error", func(t *testing.T) {
		s := statsRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RebuildStats(ctx); err == nil {
			t.Error("RebuildStats on a closed store = nil, want an error")
		}
	})
}

// TestStatsStoreFailures covers SCENARIOS SF-5 and SF-6: a store or table that cannot be read or written is an
// error, never an empty answer.
func TestStatsStoreFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-5_a_closed_store_fails_every_read", func(t *testing.T) {
		s := statsRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.StatsState(ctx); err == nil {
			t.Error("StatsState on a closed store = nil, want an error")
		}
		if _, _, err := s.TaskFacts(ctx, "t1"); err == nil {
			t.Error("TaskFacts on a closed store = nil, want an error")
		}
		if _, err := s.RunFacts(ctx, "t1"); err == nil {
			t.Error("RunFacts on a closed store = nil, want an error")
		}
	})
	for _, table := range append(strings.Fields("stats_state stats_dirty task_facts run_facts events runs"), statsLedgerTable) {
		t.Run("SF-5_an_unreadable_"+table+"_fails_the_update", func(t *testing.T) {
			s := statsRig(t)
			if _, err := s.db.ExecContext(ctx, `ALTER TABLE `+table+` RENAME TO `+table+`_gone`); err != nil {
				t.Fatalf("rename %s: %v", table, err)
			}
			if _, err := s.UpdateStats(ctx); err == nil {
				t.Errorf("UpdateStats without %s = nil, want an error", table)
			}
		})
	}
	t.Run("SF-5_a_priced_ledger_gives_a_usd_equivalent", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.db.ExecContext(ctx, `UPDATE token_usage SET usd_eq = 0.5`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		tf, rf := factsOf(t, s)
		if tf.USDEq == nil || *tf.USDEq != 0.5 || len(rf) != 1 || rf[0].USDEq == nil || *rf[0].USDEq != 0.5 {
			t.Errorf("usd_eq = %v, run %v; want 0.5 on both", tf.USDEq, rf)
		}
	})
	for _, c := range []struct{ name, sql string }{
		{"nudges", `UPDATE task_facts SET nudges = 'not json'`},
	} {
		t.Run("SF-5_a_corrupt_"+c.name+"_in_task_facts_is_an_error", func(t *testing.T) {
			s := statsRig(t)
			if _, err := s.UpdateStats(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, c.sql); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.TaskFacts(ctx, "t1"); !errors.Is(err, ErrCorrupt) {
				t.Errorf("TaskFacts = %v, want ErrCorrupt", err)
			}
		})
	}
	t.Run("SF-5_a_corrupt_run_state_in_run_facts_is_an_error", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE run_facts SET state = 'bogus'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RunFacts(ctx, "t1"); !errors.Is(err, ErrCorrupt) {
			t.Errorf("RunFacts = %v, want ErrCorrupt", err)
		}
	})
}
