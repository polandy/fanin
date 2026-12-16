package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// The task ids, a daemon event detail and a ledger label of the prune tests.
const (
	pOld    = "pr-old"
	pOpen   = "pr-open"
	pYoung  = "pr-young"
	pBack   = "pr-back"
	pSecond = "second"
	pLabel  = "pr-impl"
)

// pruneWindow and pruneDaemon are the task and daemon windows of the prune tests.
const (
	pruneWindow = 90 * 24 * time.Hour
	pruneDaemon = 30 * 24 * time.Hour
)

// finishTask creates id, runs it and moves it to done with a merge event.
func finishTask(t *testing.T, s *Store, id string) {
	t.Helper()
	createTasks(t, s, id)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, model.TaskID(id), model.TaskRunning, ""); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: model.TaskID(id)}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, model.TaskID(id), model.TaskGating, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, model.TaskID(id), model.TaskDone, "")
	})
}

// daemonEvent appends a config reload, a daemon event without a task.
func daemonEvent(t *testing.T, s *Store, detail string) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventConfigReloaded, Detail: detail})
		return err
	})
}

// batchAt is a prune batch of the default sizes with the windows measured back from now.
func batchAt(now time.Time) EventPrune {
	return EventPrune{Before: now.Add(-pruneWindow), DaemonBefore: now.Add(-pruneDaemon), Tasks: EventPruneTasks,
		Daemon: EventPruneDaemon}
}

func mustUpdate(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.UpdateStats(context.Background()); err != nil {
		t.Fatalf("UpdateStats: %v", err)
	}
}

func mustPrune(t *testing.T, s *Store, b EventPrune) EventsPruned {
	t.Helper()
	got, err := s.PruneEvents(context.Background(), b)
	if err != nil {
		t.Fatalf("PruneEvents(%+v): %v", b, err)
	}
	return got
}

func daemonDetails(t *testing.T, s *Store) []string {
	t.Helper()
	evs, err := s.EventsAfter(context.Background(), 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		if e.TaskID == "" && e.Type == model.EventConfigReloaded {
			out = append(out, e.Detail)
		}
	}
	return out
}

// TestPruneEventsSF17: see SCENARIOS SF-17. The retention prune takes a finished task's events whole, once it finished
// before the window and all its events lie below the watermark and before the window; it keeps open tasks, events
// above the watermark, capacity changes and the newest daemon event of each project and type.
func TestPruneEventsSF17(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-17_a_finished_task_past_the_window_goes_whole_and_is_marked", func(t *testing.T) {
		s, clk := newStore(t)
		finishTask(t, s, pOld)
		createTasks(t, s, pOpen)
		if _, err := s.RecordCapacity(ctx, []model.HostCapacity{{Host: "h1", Slots: 1, Reachable: true}}); err != nil {
			t.Fatal(err)
		}
		daemonEvent(t, s, "first")
		daemonEvent(t, s, pSecond)
		before := len(eventTypes(t, s, pOld))
		mustUpdate(t, s)
		clk.Advance(pruneWindow + 24*time.Hour)
		finishTask(t, s, pYoung)
		mustUpdate(t, s)
		got := mustPrune(t, s, batchAt(clk.Now()))
		if want := (EventsPruned{Tasks: 1, TaskEvents: before, DaemonEvents: 1}); got != want {
			t.Errorf("PruneEvents = %+v, want %+v", got, want)
		}
		if evs := eventTypes(t, s, pOld); len(evs) != 0 {
			t.Errorf("events of the old task = %v, want none", evs)
		}
		for _, id := range []model.TaskID{pOpen, pYoung} {
			if len(eventTypes(t, s, id)) == 0 {
				t.Errorf("events of %s were pruned, want them kept", id)
			}
		}
		if diff := cmp.Diff([]string{pSecond}, daemonDetails(t, s)); diff != "" {
			t.Errorf("daemon events left (-want +got):\n%s", diff)
		}
		capEvs, err := s.EventsFiltered(ctx, EventsQuery{Type: model.EventCapacityChanged, Limit: 10})
		if err != nil || len(capEvs) != 1 {
			t.Errorf("capacity events = %v, %v; want the one kept", capEvs, err)
		}
		mark, ok, err := s.PrunedEvents(ctx, pOld)
		if err != nil || !ok || mark.Events != before || mark.ThroughSeq == 0 || !mark.At.Equal(clk.Now()) {
			t.Errorf("PrunedEvents(old) = %+v, %v, %v; want %d events marked at %s", mark, ok, err, before, clk.Now())
		}
		if _, ok, err := s.PrunedEvents(ctx, pYoung); err != nil || ok {
			t.Errorf("PrunedEvents(young) = %v, %v; want no mark", ok, err)
		}
	})
	t.Run("SF-17_an_open_task_of_any_age_stays", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, pOpen)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, pOpen, model.TaskRunning, "")
		})
		mustUpdate(t, s)
		clk.Advance(10 * pruneWindow)
		if got := mustPrune(t, s, batchAt(clk.Now())); got.Tasks != 0 || len(eventTypes(t, s, pOpen)) == 0 {
			t.Errorf("PruneEvents = %+v with the open task's events %v; want them kept", got, eventTypes(t, s, pOpen))
		}
	})
	t.Run("SF-17_a_task_back_from_terminal_stays_though_its_facts_say_finished", func(t *testing.T) {
		s, clk := newStore(t)
		finishTask(t, s, pBack)
		mustUpdate(t, s)
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET state = ? WHERE id = ?`, string(model.TaskQueued), pBack); err != nil {
			t.Fatal(err)
		}
		clk.Advance(2 * pruneWindow)
		if got := mustPrune(t, s, batchAt(clk.Now())); got.Tasks != 0 {
			t.Errorf("PruneEvents = %+v; want the queued task kept", got)
		}
	})
	t.Run("SF-17_nothing_above_the_watermark_goes", func(t *testing.T) {
		s, clk := newStore(t)
		finishTask(t, s, pOld)
		daemonEvent(t, s, "a")
		daemonEvent(t, s, "b")
		clk.Advance(2 * pruneWindow)
		if got := mustPrune(t, s, batchAt(clk.Now())); got != (EventsPruned{}) {
			t.Errorf("PruneEvents before any update = %+v, want nothing", got)
		}
		mustUpdate(t, s)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: pOld})
			return err
		})
		if got := mustPrune(t, s, batchAt(clk.Now())); got.Tasks != 0 {
			t.Errorf("PruneEvents with an event of the task above the watermark = %+v, want the task kept", got)
		}
	})
	t.Run("SF-17_a_task_with_an_event_inside_the_window_stays_whole", func(t *testing.T) {
		s, clk := newStore(t)
		finishTask(t, s, pOld)
		clk.Advance(2 * pruneWindow)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: pOld})
			return err
		})
		mustUpdate(t, s)
		before := len(eventTypes(t, s, pOld))
		if got := mustPrune(t, s, batchAt(clk.Now())); got.Tasks != 0 || len(eventTypes(t, s, pOld)) != before {
			t.Errorf("PruneEvents = %+v, %d events left of %d; want none pruned", got, len(eventTypes(t, s, pOld)), before)
		}
	})
	t.Run("SF-17_nothing_goes_while_a_rebuild_is_pending", func(t *testing.T) {
		s, clk := newStore(t)
		finishTask(t, s, pOld)
		daemonEvent(t, s, "a")
		daemonEvent(t, s, "b")
		mustUpdate(t, s)
		if _, err := s.db.ExecContext(ctx, `UPDATE stats_state SET facts_version = 0 WHERE id = 1`); err != nil {
			t.Fatal(err)
		}
		clk.Advance(2 * pruneWindow)
		if got := mustPrune(t, s, batchAt(clk.Now())); got != (EventsPruned{}) {
			t.Errorf("PruneEvents with another facts version = %+v, want nothing", got)
		}
	})
	t.Run("SF-17_a_zero_window_prunes_no_side", func(t *testing.T) {
		s, clk := newStore(t)
		finishTask(t, s, pOld)
		daemonEvent(t, s, "a")
		daemonEvent(t, s, "b")
		mustUpdate(t, s)
		clk.Advance(2 * pruneWindow)
		if got := mustPrune(t, s, EventPrune{Tasks: EventPruneTasks, Daemon: EventPruneDaemon}); got != (EventsPruned{}) {
			t.Errorf("PruneEvents without windows = %+v, want nothing", got)
		}
	})
}

// TestPruneEventsBatches: see SCENARIOS SF-17. Each call is one batch of at most Tasks tasks and Daemon daemon events,
// in one transaction; a failed batch rolls back whole and the next call prunes it.
func TestPruneEventsBatches(t *testing.T) {
	ctx := context.Background()
	rig := func(t *testing.T) (*Store, EventPrune) {
		s, clk := newStore(t)
		finishTask(t, s, "t1")
		finishTask(t, s, "t2")
		for _, d := range []string{"a", "b", "c"} {
			daemonEvent(t, s, d)
		}
		mustUpdate(t, s)
		clk.Advance(2 * pruneWindow)
		return s, batchAt(clk.Now())
	}
	t.Run("SF-17_a_batch_takes_at_most_its_size", func(t *testing.T) {
		s, b := rig(t)
		b.Tasks, b.Daemon = 1, 1
		first := mustPrune(t, s, b)
		if first.Tasks != 1 || first.DaemonEvents != 1 || !first.Full(b) {
			t.Errorf("first batch = %+v, want one task and one daemon event, full", first)
		}
		second := mustPrune(t, s, b)
		if second.Tasks != 1 || second.DaemonEvents != 1 {
			t.Errorf("second batch = %+v, want the other task and daemon event", second)
		}
		if last := mustPrune(t, s, b); last != (EventsPruned{}) || last.Full(b) {
			t.Errorf("third batch = %+v, want nothing left", last)
		}
		if diff := cmp.Diff([]string{"c"}, daemonDetails(t, s)); diff != "" {
			t.Errorf("daemon events left (-want +got):\n%s", diff)
		}
	})
	t.Run("SF-17_a_failed_batch_rolls_back_and_the_retry_prunes_it", func(t *testing.T) {
		s, b := rig(t)
		if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fault_pruned BEFORE INSERT ON pruned_tasks
			WHEN NEW.task_id = 't2' BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		if got, err := s.PruneEvents(ctx, b); err == nil {
			t.Fatalf("PruneEvents with a failing mark = %+v, nil; want an error", got)
		}
		for _, id := range []model.TaskID{"t1", "t2"} {
			if len(eventTypes(t, s, id)) == 0 {
				t.Errorf("events of %s are gone after a failed batch, want the batch rolled back", id)
			}
			if _, ok, err := s.PrunedEvents(ctx, id); err != nil || ok {
				t.Errorf("PrunedEvents(%s) after a failed batch = %v, %v; want no mark", id, ok, err)
			}
		}
		if got := daemonDetails(t, s); len(got) != 3 {
			t.Errorf("daemon events after a failed batch = %v, want all three", got)
		}
		if _, err := s.db.ExecContext(ctx, `DROP TRIGGER fault_pruned`); err != nil {
			t.Fatal(err)
		}
		if got := mustPrune(t, s, b); got.Tasks != 2 {
			t.Errorf("retry = %+v, want both tasks", got)
		}
	})
	t.Run("SF-17_a_closed_store_is_an_error", func(t *testing.T) {
		s, b := rig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PruneEvents(ctx, b); err == nil {
			t.Error("PruneEvents on a closed store = nil, want an error")
		}
		if _, _, err := s.PrunedEvents(ctx, "t1"); err == nil {
			t.Error("PrunedEvents on a closed store = nil, want an error")
		}
	})
}

// TestPruneEventsKeepsFacts: see SCENARIOS SF-17. The facts of a pruned task are final: a rebuild, a facts version
// bump and a later ledger mark keep them as they were, never re-derived from the empty log.
func TestPruneEventsKeepsFacts(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	finishTask(t, s, pOld)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: pOld, Model: "m",
			Phase: model.PhaseImplementation, Label: pLabel, TokenCount: model.TokenCount{Input: 100}})
	})
	mustUpdate(t, s)
	want, ok, err := s.TaskFacts(ctx, pOld)
	if err != nil || !ok {
		t.Fatalf("TaskFacts = %v, %v", ok, err)
	}
	clk.Advance(pruneWindow + 24*time.Hour)
	if got := mustPrune(t, s, batchAt(clk.Now())); got.Tasks != 1 {
		t.Fatalf("PruneEvents = %+v, want the task pruned", got)
	}
	check := func(what string) {
		t.Helper()
		got, ok, err := s.TaskFacts(ctx, pOld)
		if err != nil || !ok {
			t.Fatalf("TaskFacts after %s = %v, %v; want the row kept", what, ok, err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("facts after %s (-before +after):\n%s", what, diff)
		}
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	check("a rebuild")
	if _, err := s.db.ExecContext(ctx, `UPDATE stats_state SET facts_version = 0 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s)
	check("a facts version bump")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: pOld, Model: "m",
			Phase: model.PhaseImplementation, Label: "late", TokenCount: model.TokenCount{Input: 50}})
	})
	mustUpdate(t, s)
	check("a ledger mark")
}
