package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// The runs of the rollback case: one rolled back, one committed under the same number.
const (
	goneRun model.RunID = "gone"
	keptRun model.RunID = "kept"
)

// otherRun is a run of task t2 that events of t1 name, so its id has no number within t1.
const otherRun model.RunID = "t2-r9"

func TestLeanEventRows(t *testing.T) {
	ctx := context.Background()

	t.Run("SQ-45_every_event_type_round_trips_through_the_dictionaries", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Slot: 1}); err != nil {
				return err
			}
			return tx.CreateRun(ctx, model.Run{ID: otherRun, TaskID: "t2", Number: 3, Slot: 2})
		})
		var want []model.Event
		for i, typ := range model.AllEventTypes {
			ev := model.Event{Type: typ, Project: []string{project, projectB}[i%2], TaskID: "t1",
				RunID: []model.RunID{"", "r1", otherRun}[i%3], Detail: "detail " + string(typ), Actor: "owner"}
			if typ == model.EventTaskState {
				ev.From, ev.To = model.TaskQueued, model.TaskRunning
			}
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				seq, err := tx.AppendEvent(ctx, ev)
				ev.Seq, ev.At = seq, tx.Now()
				return err
			})
			if ev.Seq == 0 {
				continue // an observation over its write budget
			}
			want = append(want, ev)
		}
		evs, err := s.Events(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		var got []model.Event
		for _, e := range evs {
			if slices.ContainsFunc(want, func(w model.Event) bool { return w.Seq == e.Seq }) {
				got = append(got, e)
			}
		}
		if len(want) < len(model.AllEventTypes)/2 {
			t.Fatalf("appended %d of %d event types, want most", len(want), len(model.AllEventTypes))
		}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("events read back (-want +got):\n%s", d)
		}
		var types, projects int
		if err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM event_types), (SELECT COUNT(*) FROM projects)`).
			Scan(&types, &projects); err != nil {
			t.Fatal(err)
		}
		if types != len(model.AllEventTypes) || projects != 2 {
			t.Errorf("dictionaries hold %d types and %d projects, want %d and 2: one row per name",
				types, projects, len(model.AllEventTypes))
		}
	})

	t.Run("SQ-45_a_daemon_event_keeps_its_empty_project_task_and_run", func(t *testing.T) {
		s, _ := newStore(t)
		ev := model.Event{Type: model.EventCapacityChanged, Detail: "h1"}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			ev.Seq, err = tx.AppendEvent(ctx, ev)
			ev.At = tx.Now()
			return err
		})
		evs, err := s.EventsAfter(ctx, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]model.Event{ev}, evs); d != "" {
			t.Errorf("daemon event (-want +got):\n%s", d)
		}
	})

	t.Run("SQ-45_a_rolled_back_dictionary_row_or_run_is_never_read_under_its_reused_id", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		if _, err := s.Events(ctx, "t1"); err != nil {
			t.Fatal(err)
		}
		rollback := errors.New("roll back")
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateRun(ctx, model.Run{ID: goneRun, TaskID: "t1", Number: 1, Slot: 1}); err != nil {
				return err
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: projectB, TaskID: "t1",
				RunID: goneRun}); err != nil {
				return err
			}
			ev, err := tx.LastTaskEvent(ctx, "t1", model.EventMerged)
			if err != nil || ev.Project != projectB || ev.RunID != goneRun {
				t.Errorf("read in the transaction = %+v, %v; want its own merged event", ev, err)
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatalf("Transition = %v, want the rollback", err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateRun(ctx, model.Run{ID: keptRun, TaskID: "t1", Number: 1, Slot: 1}); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: project, TaskID: "t1",
				RunID: keptRun})
			return err
		})
		ev, err := s.LastTaskEvent(ctx, "t1", model.EventWorkerNudged)
		if err != nil || ev.Type != model.EventWorkerNudged || ev.Project != project || ev.RunID != keptRun {
			t.Errorf("event after the rollback = %+v, %v; want the nudge of %s in run kept", ev, err, project)
		}
		if _, err := s.LastTaskEvent(ctx, "t1", model.EventMerged); !errors.Is(err, ErrNotFound) {
			t.Errorf("rolled back event = %v, want ErrNotFound", err)
		}
	})

	t.Run("SQ-45_the_newest_event_per_project_follows_appends_and_deletes", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, "t1")
		clk.Advance(time.Minute)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: projectB, TaskID: "t1"})
			return err
		})
		clk.Advance(time.Minute)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: project, TaskID: "t1"})
			return err
		})
		latest := func() map[string]model.EventType {
			t.Helper()
			evs, err := s.LatestEvents(ctx)
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]model.EventType{}
			for _, e := range evs {
				out[e.Project] = e.Type
			}
			return out
		}
		if d := cmp.Diff(map[string]model.EventType{project: model.EventWorkerNudged, projectB: model.EventMerged},
			latest()); d != "" {
			t.Errorf("latest events (-want +got):\n%s", d)
		}
		if at, ok, err := s.LastEventAt(ctx, project); err != nil || !ok || !at.Equal(t0.Add(2*time.Minute)) {
			t.Errorf("LastEventAt = %v, %v, %v; want the nudge's time", at, ok, err)
		}
		err := s.inTx(ctx, named("test"), nil, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE type_id IN (SELECT id FROM event_types
				WHERE name IN (?, ?))`, string(model.EventWorkerNudged), string(model.EventMerged)); err != nil {
				return err
			}
			return afterEventsDeleted(ctx, tx)
		})
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff(map[string]model.EventType{project: model.EventTaskCreated}, latest()); d != "" {
			t.Errorf("latest events after the delete (-want +got):\n%s", d)
		}
		if _, ok, err := s.LastEventAt(ctx, projectB); ok || err != nil {
			t.Errorf("LastEventAt of a project without events = %v, %v; want none", ok, err)
		}
	})
}

// eventQueries runs every read of the events table in the store and returns the query texts it sent.
func eventQueries(t *testing.T) (*Store, []string) {
	t.Helper()
	ctx := context.Background()
	var mu sync.Mutex
	seen := map[string]bool{}
	s, err := Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0), WithReadHook(func(q string) error {
		if (strings.Contains(q, " events e") || strings.Contains(q, "FROM events")) && !strings.Contains(q, "events_old") {
			mu.Lock()
			seen[q] = true
			mu.Unlock()
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	closeOnCleanup(t, s)
	createTasks(t, s, "t1")
	from, to := t0.Add(-time.Hour), t0.Add(time.Hour)
	ids := []model.TaskID{"t1"}
	reads := []func() error{
		func() error { _, err := s.Events(ctx, "t1"); return err },
		func() error { _, err := s.TaskEventsAfter(ctx, "t1", 0, 10); return err },
		func() error { _, err := s.EventsAfter(ctx, 0, 10); return err },
		func() error {
			_, err := s.EventsFiltered(ctx, EventsQuery{Type: model.EventMerged, Limit: 1})
			return err
		},
		func() error { _, err := s.EventsFiltered(ctx, EventsQuery{Task: "t1", Limit: 1}); return err },
		func() error { _, err := s.EventsFiltered(ctx, EventsQuery{Project: project, Limit: 1}); return err },
		func() error {
			_, err := s.EventsFiltered(ctx, EventsQuery{Type: model.EventMerged, Project: project, Limit: 1})
			return err
		},
		func() error { _, err := s.LastTaskEvent(ctx, "t1", model.EventTaskCreated); return err },
		func() error {
			_, err := s.LastProjectEvent(ctx, project, model.EventTaskCreated)
			return err
		},
		func() error { _, err := s.ProjectEventsAfter(ctx, project, model.EventMerged, 0); return err },
		func() error { _, err := s.LastEventSeq(ctx); return err },
		func() error { _, _, err := s.LastEventAt(ctx, project); return err },
		func() error { _, err := s.LatestEvents(ctx); return err },
		func() error { _, err := s.LastTaskEvents(ctx, "t1", 5); return err },
		func() error { _, err := s.TaskEventsOfType(ctx, "t1", model.EventTaskCreated); return err },
		func() error { _, err := s.LatestEventsOf(ctx, model.EventGateVerdict, ids); return err },
		func() error { _, err := s.EventCounts(ctx); return err },
		func() error { _, err := s.FindingCounts(ctx); return err },
		func() error { _, err := s.NudgeCounts(ctx, "t1"); return err },
		func() error { _, err := s.NudgeCountsOf(ctx, ids); return err },
		func() error { _, err := s.MetricsData(ctx); return err },
		func() error { _, err := s.AfterWindowData(ctx, project, from); return err },
		func() error { _, err := s.RedCauses(ctx, project, from, to); return err },
		func() error { _, err := s.RedEvidence(ctx, project, model.RedCause("test"), from, to, 3); return err },
		func() error { _, err := s.Interventions(ctx, project, from, to); return err },
		func() error { _, err := s.statsDataUncached(ctx, from, to); return err },
		func() error { _, err := s.CacheWaitInputs(ctx, from, to); return err },
		func() error { _, err := s.EventRates(ctx, from); return err },
		func() error {
			_, err := s.TopEventSource(ctx, model.EventMerged, from)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			return err
		},
		func() error { _, err := s.UpdateStats(ctx); return err },
		func() error { _, err := s.SlotHourly(ctx, from, to); return err },
		func() error {
			_, err := s.CIPending(ctx, model.CIObservation{Project: project, PR: 1, Head: "abc"})
			return err
		},
		func() error {
			_, err := s.PruneEvents(ctx, EventPrune{Before: to, Tasks: 1, DaemonBefore: to, Daemon: 1})
			return err
		},
	}
	for i, read := range reads {
		if err := read(); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.LastTaskEvent(ctx, "t1", model.EventTaskCreated); err != nil {
			return err
		}
		if _, err := tx.QueuedBy(ctx, "t1"); err != nil {
			return err
		}
		_, err := tx.AskedFromArbiter(ctx, "q1")
		return err
	})
	mu.Lock()
	defer mu.Unlock()
	out := make([]string, 0, len(seen))
	for q := range seen {
		out = append(out, q)
	}
	slices.Sort(out)
	return s, out
}

// fullReads are the event reads that walk the whole table on purpose, with why.
var fullReads = map[string]string{
	"COUNT(*) FROM events e\n\t\tGROUP BY e.project_id, e.type_id": "EventCounts counts every row",
	"SELECT DISTINCT task_id FROM events WHERE at > ?":             "the cache wait window is by time, which has no index",
	"FROM events e\n\t\tJOIN tasks t":                              "the daily retention pass lists the prunable tasks",
}

// TestEventReadPlans: see SCENARIOS SQ-45, SQ-21. Every read of events searches an index or the seq key; an ordered
// read takes its order from it, never from a temp B-tree.
func TestEventReadPlans(t *testing.T) {
	ctx := context.Background()
	s, queries := eventQueries(t)
	if len(queries) < 35 {
		t.Fatalf("captured %d event queries, want at least 35: the reads above were not sent", len(queries))
	}
	for _, q := range queries {
		plan := queryPlan(ctx, t, s, q)
		text := strings.Join(plan, "; ")
		full := ""
		for part, why := range fullReads {
			if strings.Contains(q, part) {
				full = why
			}
		}
		if full != "" {
			continue
		}
		for _, step := range plan {
			if strings.HasPrefix(step, "SCAN e") || strings.HasPrefix(step, "SCAN events") {
				t.Errorf("query %q scans events (%s); search an index", q, text)
			}
		}
		if !strings.Contains(text, "INDEX events_") && !strings.Contains(text, "INTEGER PRIMARY KEY") &&
			!strings.Contains(text, "project_latest") && !slices.Contains(plan, "SEARCH events") {
			t.Errorf("query %q uses no events index (%s)", q, text)
		}
		// A read of several types merges their ranges of events_type and sorts only the rows it matched.
		several := strings.Contains(q, "e.type_id IN (SELECT id FROM event_types WHERE name IN (?, ?")
		if strings.Contains(q, "ORDER BY e.seq") && strings.Contains(text, "TEMP B-TREE") && !several {
			t.Errorf("ordered query %q sorts in a temp B-tree (%s)", q, text)
		}
	}
}

// oldEvent is a row of the events table before migration 0105.
type oldEvent struct {
	Seq                            int64
	Type, Project, Task, Run       string
	At                             int64
	Detail, From, To, Actor, Attrs string
}

func readOldEvents(t *testing.T, db *sql.DB, table string) []oldEvent {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT seq, type, project, task_id, run_id, at, detail,
		from_state, to_state, actor, attrs FROM `+table+` ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := scanAll(rows, func(sc scanner) (oldEvent, error) {
		var e oldEvent
		return e, sc.Scan(&e.Seq, &e.Type, &e.Project, &e.Task, &e.Run, &e.At, &e.Detail, &e.From, &e.To, &e.Actor,
			&e.Attrs)
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// fixtureEvents is how many events the migration fixture holds: more than two batches.
const fixtureEvents = 2*EventRebuildBatch + 777

// oldEventStore writes a database at the schema before migration 0105 with fixtureEvents events: gaps in seq, task
// events with and without a run, a run id of another task, daemon events without project, task or run, and a
// sequence above the newest seq. It returns the path and the rows.
func oldEventStore(t *testing.T) (string, []oldEvent, int64) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, leanEventsMigration))
	if err != nil {
		t.Fatal(err)
	}
	addPermissionColumns(t, old)
	leanEventsOn(t, old)
	createTasks(t, old, "t1", "t2")
	mustTx(t, old, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: "t1-run-1", TaskID: "t1", Number: 1, Slot: 1}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: otherRun, TaskID: "t2", Number: 9, Slot: 2})
	})
	leanEventsOff(t, old)
	dropPermissionColumns(t, old)
	if _, err := old.db.ExecContext(ctx, `
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?1)
		INSERT INTO events (type, project, task_id, run_id, at, detail, from_state, to_state, actor, attrs)
		SELECT CASE i % 4 WHEN 0 THEN 'capacity_changed' WHEN 1 THEN 'worker_nudged' WHEN 2 THEN 'merged'
			ELSE 'task_state' END,
			CASE i % 4 WHEN 0 THEN '' ELSE CASE i % 3 WHEN 0 THEN ?2 ELSE ?3 END END,
			CASE i % 4 WHEN 0 THEN '' ELSE CASE i % 2 WHEN 0 THEN 't1' ELSE 't2' END END,
			CASE WHEN i % 4 = 0 THEN '' WHEN i % 5 = 0 THEN 't1-run-1' WHEN i % 7 = 0 THEN ?4 ELSE '' END,
			?5 + i, 'detail ' || i,
			CASE i % 4 WHEN 3 THEN 'queued' ELSE '' END, CASE i % 4 WHEN 3 THEN 'running' ELSE '' END,
			CASE i % 6 WHEN 0 THEN 'owner' ELSE '' END, CASE i % 8 WHEN 1 THEN '{"kind":"fix"}' ELSE '' END
		FROM n;
		DELETE FROM events WHERE seq % 97 = 0 OR seq = (SELECT MAX(seq) FROM events);`,
		fixtureEvents, project, projectB, string(otherRun), toDB(t0)); err != nil {
		t.Fatal(err)
	}
	var sequence int64
	if err := old.db.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = 'events'`).Scan(&sequence); err != nil {
		t.Fatal(err)
	}
	want := readOldEvents(t, old.db, "events")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	return path, want, sequence
}

// checkRebuilt compares the migrated events, read through events_v and the store, with the old rows.
func checkRebuilt(t *testing.T, s *Store, want []oldEvent, sequence int64) {
	t.Helper()
	ctx := context.Background()
	if d := cmp.Diff(want, readOldEvents(t, s.db, "events_v")); d != "" {
		t.Errorf("events after the rebuild (-want +got):\n%s", d)
	}
	evs, err := s.EventsAfter(ctx, 0, len(want)+1)
	if err != nil || len(evs) != len(want) {
		t.Fatalf("EventsAfter = %d events, %v; want %d", len(evs), err, len(want))
	}
	for _, table := range []string{"events_old", "event_rebuild"} {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, table).Scan(&n); err != nil || n != 0 {
			t.Errorf("table %s after the rebuild: %d, %v; want it dropped", table, n, err)
		}
	}
	var kept int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM event_run_ids`).Scan(&kept); err != nil || kept == 0 {
		t.Errorf("kept run ids = %d, %v; want the ones of another task", kept, err)
	}
	var seq int64
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		seq, err = tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: "t1"})
		return err
	})
	if seq <= sequence {
		t.Errorf("first new seq = %d, want above the old sequence %d", seq, sequence)
	}
	latest, err := s.LatestEvents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest) != 3 {
		t.Errorf("latest events = %d projects, want 3 (two and the daemon's)", len(latest))
	}
}

func TestLeanEventsMigration(t *testing.T) {
	ctx := context.Background()

	t.Run("SQ-46_the_rebuild_keeps_every_event_and_seq", func(t *testing.T) {
		path, want, sequence := oldEventStore(t)
		if len(want) < 2*EventRebuildBatch {
			t.Fatalf("fixture holds %d events, want more than two batches", len(want))
		}
		s, err := Open(ctx, path, clock.NewManual(t0))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		closeOnCleanup(t, s)
		checkRebuilt(t, s, want, sequence)
	})

	t.Run("SQ-46_an_interrupted_rebuild_resumes_without_loss_or_duplicate", func(t *testing.T) {
		path, want, sequence := oldEventStore(t)
		batches := 0
		_, err := Open(ctx, path, clock.NewManual(t0), WithReadHook(func(q string) error {
			if q != rebuildBatchSQL {
				return nil
			}
			batches++
			if batches == 2 {
				return errors.New("injected crash")
			}
			return nil
		}))
		if err == nil || !strings.Contains(err.Error(), "injected crash") {
			t.Fatalf("Open = %v, want the injected crash", err)
		}
		if _, err := open(ctx, path, clock.NewManual(t0), migrationFS, ReadOnly()); !errors.Is(err, ErrSchemaMismatch) {
			t.Errorf("read-only open mid rebuild = %v, want %v", err, ErrSchemaMismatch)
		}
		db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		var done, copied int64
		if err := db.QueryRowContext(ctx, `SELECT (SELECT done_seq FROM event_rebuild), (SELECT COUNT(*) FROM events)`).
			Scan(&done, &copied); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if copied != EventRebuildBatch || done != want[EventRebuildBatch-1].Seq {
			t.Errorf("after the crash: %d events copied up to seq %d, want one batch of %d up to %d", copied, done,
				EventRebuildBatch, want[EventRebuildBatch-1].Seq)
		}
		s, err := Open(ctx, path, clock.NewManual(t0))
		if err != nil {
			t.Fatalf("Open after the crash: %v", err)
		}
		closeOnCleanup(t, s)
		checkRebuilt(t, s, want, sequence)
	})
}

// TestLeanEventRowFaults: see SCENARIOS SQ-45. An unreadable dictionary, run number or late result check fails the
// read or the append; it never names an event wrong.
func TestLeanEventRowFaults(t *testing.T) {
	ctx := context.Background()
	errFault := errors.New("injected fault")
	appendRun := func(tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: "t1", RunID: "r1"})
		return err
	}
	for _, tc := range []struct {
		name, frag string
		act        func(s *Store) error
	}{
		{"type_dictionary", "SELECT id, name FROM event_types", func(s *Store) error { return second(s.Events(ctx, "t1")) }},
		{"project_dictionary", "SELECT id, name FROM projects", func(s *Store) error { return second(s.Events(ctx, "t1")) }},
		{"run_numbers", "SELECT number, id FROM runs", func(s *Store) error { return second(s.Events(ctx, "t1")) }},
		{"type_row_in_a_transition", "SELECT name FROM event_types WHERE id", func(s *Store) error {
			return s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				return second(tx.LastTaskEvent(ctx, "t1", model.EventMerged))
			})
		}},
		{"type_id_on_append", "SELECT id FROM event_types WHERE name", func(s *Store) error {
			return s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return appendRun(tx) })
		}},
		{"run_number_on_append", "SELECT number FROM runs WHERE id", func(s *Store) error {
			return s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return appendRun(tx) })
		}},
		{"late_result_check", "SELECT EXISTS (SELECT 1 FROM events e", func(s *Store) error {
			return s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventLateResult, Project: project, TaskID: "t1",
					RunID: "r1", Detail: "done_pr"})
				return err
			})
		}},
	} {
		t.Run("SQ-45_unreadable_"+tc.name, func(t *testing.T) {
			var mu sync.Mutex
			armed := false
			path := filepath.Join(t.TempDir(), "fanin.db")
			seedFresh(t, path)
			s, err := Open(ctx, path, clock.NewManual(t0), WithReadHook(func(q string) error {
				mu.Lock()
				defer mu.Unlock()
				if armed && strings.Contains(q, tc.frag) {
					return errFault
				}
				return nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			closeOnCleanup(t, s)
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Slot: 1}); err != nil {
					return err
				}
				return appendRun(tx)
			})
			mu.Lock()
			armed = true
			mu.Unlock()
			if err := tc.act(s); !errors.Is(err, errFault) {
				t.Errorf("with %q failing: %v, want the fault", tc.frag, err)
			}
		})
	}
}
