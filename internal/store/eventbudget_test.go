package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// newUnsyncedStore opens a store without fsync, for tests that commit thousands of transactions.
func newUnsyncedStore(t *testing.T) (*Store, *clock.Manual) {
	t.Helper()
	clk := clock.NewManual(t0)
	path := filepath.Join(t.TempDir(), "fanin.db")
	seedFresh(t, path)
	s, err := Open(context.Background(), path, clk, WithoutSync())
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	closeOnCleanup(t, s)
	return s, clk
}

// writeProgress commits one transaction that writes the event cursor of cursor and appends one progress of id.
func writeProgress(ctx context.Context, s *Store, id model.TaskID, cursor string) error {
	return s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetEventCursor(ctx, cursor, 1); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: id, Detail: "x"})
		return err
	})
}

// countTypes counts the events of id per type.
func countTypes(t *testing.T, s *Store, id model.TaskID) map[model.EventType]int {
	t.Helper()
	out := map[model.EventType]int{}
	for _, typ := range eventTypes(t, s, id) {
		out[typ]++
	}
	return out
}

// suppressedEvents returns the event_suppressed events of id.
func suppressedEvents(t *testing.T, s *Store, id model.TaskID) []model.Event {
	t.Helper()
	evs, err := s.Events(context.Background(), id)
	if err != nil {
		t.Fatalf("Events(%s): %v", id, err)
	}
	var out []model.Event
	for _, e := range evs {
		if e.Type == model.EventSuppressed {
			out = append(out, e)
		}
	}
	return out
}

// TestEventBudgetSQ22: see SCENARIOS SQ-22, SQ-23. A writer appending the same observation 10 000 times in one clock
// second leaves the limit plus one event_suppressed, and every transaction's row write commits.
func TestEventBudgetSQ22(t *testing.T) {
	ctx := context.Background()
	s, clk := newUnsyncedStore(t)
	createTasks(t, s, "t1", "t2")
	const writes = 10000
	for i := range writes {
		if i%10 == 0 {
			clk.Advance(time.Second / writes)
		}
		if err := writeProgress(ctx, s, "t1", "c"+strconv.Itoa(i)); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	got := countTypes(t, s, "t1")
	want := map[model.EventType]int{model.EventTaskCreated: 1, model.EventProgress: model.ObservationEventLimit,
		model.EventSuppressed: 1}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("events of t1 (-want +got):\n%s", diff)
	}
	sup := suppressedEvents(t, s, "t1")
	if len(sup) == 1 {
		wantAttrs := model.Attrs{model.AttrSuppressedType: string(model.EventProgress), model.AttrDropped: "1"}
		if diff := cmp.Diff(wantAttrs, sup[0].Attrs); diff != "" {
			t.Errorf("event_suppressed attrs (-want +got):\n%s", diff)
		}
	}
	cursors, err := s.EventCursors(ctx)
	if err != nil {
		t.Fatalf("EventCursors: %v", err)
	}
	if len(cursors) != writes {
		t.Errorf("event cursors = %d, want %d: every transaction's row write commits", len(cursors), writes)
	}
	if diff := cmp.Diff(map[model.EventType]int64{model.EventProgress: writes - model.ObservationEventLimit},
		s.SuppressedCounts()); diff != "" {
		t.Errorf("SuppressedCounts (-want +got):\n%s", diff)
	}
	appendProgress(t, s, "t2", 1)
	if n := countTypes(t, s, "t2")[model.EventProgress]; n != 1 {
		t.Errorf("progress of t2 = %d, want 1: each task has its own budget", n)
	}
}

// TestEventBudgetWindowSQ23: see SCENARIOS SQ-22, SQ-23. The window slides on the injected clock: a sustained burst
// appends one event_suppressed per window, which counts the drops since the one before; once the window passed, the
// task appends again.
func TestEventBudgetWindowSQ23(t *testing.T) {
	ctx := context.Background()
	s, clk := newUnsyncedStore(t)
	createTasks(t, s, "t1")
	burst := func(n int) {
		t.Helper()
		for i := range n {
			if err := writeProgress(ctx, s, "t1", "c"); err != nil {
				t.Fatalf("write %d: %v", i, err)
			}
		}
	}
	burst(model.ObservationEventLimit + 5)
	clk.Advance(model.EventBudgetWindow / 2)
	burst(5)
	if n := len(suppressedEvents(t, s, "t1")); n != 1 {
		t.Fatalf("event_suppressed inside one window = %d, want 1", n)
	}
	clk.Advance(model.EventBudgetWindow/2 - time.Second)
	burst(3)
	sup := suppressedEvents(t, s, "t1")
	if len(sup) != 1 {
		t.Fatalf("event_suppressed before the window passed = %d, want 1", len(sup))
	}
	clk.Advance(time.Second)
	burst(model.ObservationEventLimit + 2)
	sup = suppressedEvents(t, s, "t1")
	if len(sup) != 2 {
		t.Fatalf("event_suppressed after the window passed = %d, want 2", len(sup))
	}
	if got, want := sup[1].Attrs[model.AttrDropped], strconv.Itoa(4+5+3+1); got != want {
		t.Errorf("dropped of the second event_suppressed = %s, want %s: the drops since the first", got, want)
	}
	if got, want := countTypes(t, s, "t1")[model.EventProgress], 2*model.ObservationEventLimit; got != want {
		t.Errorf("progress = %d, want %d: the passed window frees the budget", got, want)
	}
}

// TestEventBudgetStateExemptSQ24: see SCENARIOS SQ-24. State-carrying events are never suppressed at any rate.
func TestEventBudgetStateExemptSQ24(t *testing.T) {
	s, _ := newUnsyncedStore(t)
	createTasks(t, s, "t1")
	const n = 3 * model.ObservationEventLimit
	types := []model.EventType{model.EventTaskState, model.EventMerged, model.EventPROpened}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, typ := range types {
			for range n {
				ev := model.Event{Type: typ, Project: project, TaskID: "t1", Detail: "x"}
				if typ == model.EventTaskState {
					ev.From, ev.To = model.TaskQueued, model.TaskQueued
				}
				if _, err := tx.AppendEvent(ctx, ev); err != nil {
					return err
				}
			}
		}
		return nil
	})
	got := countTypes(t, s, "t1")
	want := map[model.EventType]int{model.EventTaskCreated: 1}
	for _, typ := range types {
		want[typ] = n
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("events of t1 (-want +got):\n%s", diff)
	}
}

// TestEventBudgetRollbackSQ23: see SCENARIOS SQ-23. An event_suppressed that cannot be appended rolls the transaction
// back like any other write: its row write is gone and the budget is as before, so the next drop records it again.
func TestEventBudgetRollbackSQ23(t *testing.T) {
	ctx := context.Background()
	s, _ := newUnsyncedStore(t)
	createTasks(t, s, "t1")
	appendProgress(t, s, "t1", model.ObservationEventLimit)
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TRIGGER no_suppressed BEFORE INSERT ON events
		WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = '%s') BEGIN SELECT RAISE(ABORT, 'refused'); END`, model.EventSuppressed)); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if err := writeProgress(ctx, s, "t1", "rolled-back"); err == nil {
		t.Fatal("write with a failing event_suppressed = nil, want the error")
	}
	cursors, err := s.EventCursors(ctx)
	if err != nil {
		t.Fatalf("EventCursors: %v", err)
	}
	if _, ok := cursors["rolled-back"]; ok {
		t.Error("the row write of the failed transaction committed; want it rolled back")
	}
	if got := s.SuppressedCounts(); len(got) != 0 {
		t.Errorf("SuppressedCounts after a rollback = %v, want none", got)
	}
	if _, err := s.db.ExecContext(ctx, `DROP TRIGGER no_suppressed`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if err := writeProgress(ctx, s, "t1", "kept"); err != nil {
		t.Fatalf("write after the trigger is gone: %v", err)
	}
	if sup := suppressedEvents(t, s, "t1"); len(sup) != 1 || sup[0].Attrs[model.AttrDropped] != "1" {
		t.Errorf("event_suppressed = %v, want one with dropped 1", sup)
	}
}
