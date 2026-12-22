package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS SF-31
func TestQueueWait(t *testing.T) {
	ctx := context.Background()
	record := func(t *testing.T, s *Store, kind model.WaitKind) bool {
		t.Helper()
		var did bool
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			did, err = tx.RecordQueueWait(ctx, "alpha", "t1", kind, "waits")
			return err
		})
		return did
	}
	events := func(t *testing.T, s *Store) int {
		t.Helper()
		evs, err := s.Events(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, ev := range evs {
			if ev.Type == model.EventQueueWaiting {
				n++
			}
		}
		return n
	}
	t.Run("SF-31_a_kind_records_an_event_only_when_it_changes", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
		for i, tc := range []struct {
			kind model.WaitKind
			want bool
		}{{model.WaitSlotsBusy, true}, {model.WaitSlotsBusy, false}, {model.WaitHold, true}, {model.WaitSlotsBusy, true}} {
			if got := record(t, s, tc.kind); got != tc.want {
				t.Errorf("step %d: record %s = %v, want %v", i, tc.kind, got, tc.want)
			}
		}
		if n := events(t, s); n != 3 {
			t.Errorf("queue_waiting events = %d, want 3", n)
		}
	})
	for _, table := range []string{"queue_wait", "queue_wait_at", tableEvents} {
		t.Run("SF-31_a_failed_write_of_"+table+"_records_neither_row_nor_event", func(t *testing.T) {
			s, _ := newStore(t)
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
			if _, err := s.db.Exec(`CREATE TRIGGER fault BEFORE INSERT ON ` + table +
				` BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
				t.Fatal(err)
			}
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				_, err := tx.RecordQueueWait(ctx, "alpha", "t1", model.WaitHold, "waits")
				return err
			})
			if err == nil {
				t.Fatal("RecordQueueWait = nil, want the write error")
			}
			kinds, err := s.QueueWaits(ctx, "alpha")
			if err != nil {
				t.Fatal(err)
			}
			recent, err := s.RecentQueueWaits(ctx, "alpha", t0.Add(-time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			if len(kinds) != 0 || len(recent) != 0 || events(t, s) != 0 {
				t.Errorf("after the failed write: rows %v, times %v, events %d, want none", kinds, recent, events(t, s))
			}
		})
	}
	t.Run("SF-31_unreadable_wait_times_are_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.db.Exec(`DROP TABLE queue_wait_at`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecentQueueWaits(ctx, "alpha", t0); err == nil {
			t.Error("RecentQueueWaits = nil, want the read error")
		}
	})
	t.Run("SF-31_a_failed_prune_keeps_row_and_time", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
		record(t, s, model.WaitHold)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "dropped")
		})
		if _, err := s.db.Exec(`CREATE TRIGGER fault BEFORE DELETE ON queue_wait
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		if err := s.PruneQueueWaits(ctx, "alpha"); err == nil {
			t.Fatal("PruneQueueWaits = nil, want the delete error")
		}
		recent, err := s.RecentQueueWaits(ctx, "alpha", t0.Add(-time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if !recent["t1"][model.WaitHold] {
			t.Errorf("wait times after the failed prune = %v, want hold of t1", recent)
		}
	})
	t.Run("SF-31_prune_drops_the_kinds_of_tasks_that_left_the_queue_of_that_project_only", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
		record(t, s, model.WaitSlotsBusy)
		if err := s.PruneQueueWaits(ctx, "other"); err != nil {
			t.Fatal(err)
		}
		got, err := s.QueueWaits(ctx, "alpha")
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff(map[model.TaskID]model.WaitKind{"t1": model.WaitSlotsBusy}, got); d != "" {
			t.Errorf("kinds after another project's prune (-want +got):\n%s", d)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "dropped")
		})
		if err := s.PruneQueueWaits(ctx, "alpha"); err != nil {
			t.Fatal(err)
		}
		if got, _ = s.QueueWaits(ctx, "alpha"); len(got) != 0 {
			t.Errorf("kinds after the prune = %v, want none", got)
		}
	})
	t.Run("SF-31_a_closed_store_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.QueueWaits(ctx, "alpha"); err == nil {
			t.Error("QueueWaits on a closed store = nil, want an error")
		}
		if err := s.PruneQueueWaits(ctx, "alpha"); err == nil {
			t.Error("PruneQueueWaits on a closed store = nil, want an error")
		}
	})
}
