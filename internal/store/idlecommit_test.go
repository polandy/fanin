package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// closed reports whether ch is closed.
func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// TestSQ50TransitionWithoutRowChange, see SCENARIOS SQ-50: only a commit that changed a row signals and counts.
func TestSQ50TransitionWithoutRowChange(t *testing.T) {
	progress := func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: holderA, Detail: "x"})
		return err
	}
	for _, tc := range []struct {
		name string
		// overBudget spends holderA's progress budget first and records its event_suppressed.
		overBudget bool
		fn         func(ctx context.Context, tx *Tx) error
		changes    bool
		dropped    int64
	}{
		{name: "SQ-50_a_transition_that_does_nothing_is_silent", fn: func(context.Context, *Tx) error { return nil }},
		{name: "SQ-50_a_transition_that_only_reads_is_silent", fn: func(ctx context.Context, tx *Tx) error {
			_, err := tx.LastTaskEvent(ctx, holderA, model.EventTaskCreated)
			return err
		}},
		{name: "SQ-50_an_update_that_matches_no_row_is_silent", fn: func(ctx context.Context, tx *Tx) error {
			_, err := tx.tx.ExecContext(ctx, `UPDATE tasks SET title = 'x' WHERE id = 'nope'`)
			return err
		}},
		{name: "SQ-50_a_dropped_event_alone_is_silent_and_still_counted_as_dropped", overBudget: true, fn: progress, dropped: 1},
		{name: "SQ-50_a_dropped_event_beside_a_row_signals", overBudget: true, changes: true, dropped: 1,
			fn: func(ctx context.Context, tx *Tx) error {
				if err := progress(ctx, tx); err != nil {
					return err
				}
				return tx.CreateTask(ctx, task("t2"))
			}},
		{name: "SQ-50_an_inserted_row_signals_and_counts_once", changes: true,
			fn: func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t2")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newUnsyncedStore(t)
			createTasks(t, s, holderA)
			if tc.overBudget {
				for range model.ObservationEventLimit + 1 {
					mustTx(t, s, progress)
				}
			}
			changed, writes, dropped := s.Changed(), s.WriteCount(), s.SuppressedCounts()[model.EventProgress]
			mustTx(t, s, tc.fn)
			want := uint64(0)
			if tc.changes {
				want = 1
			}
			if got := s.WriteCount() - writes; got != want {
				t.Errorf("WriteCount rose by %d, want %d", got, want)
			}
			if got := closed(changed); got != tc.changes {
				t.Errorf("Changed closed = %v, want %v", got, tc.changes)
			}
			if got := s.SuppressedCounts()[model.EventProgress] - dropped; got != tc.dropped {
				t.Errorf("suppressed progress rose by %d, want %d", got, tc.dropped)
			}
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t3")) })
			if !closed(changed) || s.WriteCount() != writes+want+1 {
				t.Errorf("after a real write: Changed closed = %v, WriteCount rose by %d; want true and %d",
					closed(changed), s.WriteCount()-writes, want+1)
			}
		})
	}
}

// TestSQ50UnreadableChangeCount, see SCENARIOS SQ-50: a change count that cannot be read rolls back.
func TestSQ50UnreadableChangeCount(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name   string
		failAt int
	}{{"SQ-50_before_fn", 1}, {"SQ-50_after_fn", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newUnsyncedStore(t)
			reads := 0
			s.cache.readHook = func(q string) error {
				if q == "SELECT total_changes()" {
					if reads++; reads == tc.failAt {
						return boom
					}
				}
				return nil
			}
			changed, writes := s.Changed(), s.WriteCount()
			create := func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) }
			if err := s.Transition(t.Context(), create); !errors.Is(err, boom) {
				t.Fatalf("Transition = %v, want the failed read", err)
			}
			if closed(changed) || s.WriteCount() != writes {
				t.Error("a rolled-back transition signalled or counted")
			}
			mustTx(t, s, create) // the task does not exist: the first try left nothing
		})
	}
}
