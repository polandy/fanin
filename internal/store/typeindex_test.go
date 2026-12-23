package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	typeIndexMigration = "0118_events_task_type.sql"
	typeIndexSeek      = "events_task_type (task_id=? AND type_id=?)"
)

// TestTaskTypeReadPlans covers SCENARIOS SQ-48: each read by task and type searches events_task_type.
func TestTaskTypeReadPlans(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var seen []string
	path := filepath.Join(t.TempDir(), "fanin.db")
	seedFresh(t, path)
	s, err := Open(ctx, path, clock.NewManual(t0), WithReadHook(func(q string) error {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(q, "FROM events") && strings.Contains(q, "type_id = ") {
			seen = append(seen, q)
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	closeOnCleanup(t, s)
	createTasks(t, s, holderA)
	ids := []model.TaskID{holderA}
	typ := model.EventTaskCreated
	inTx := func(fn func(ctx context.Context, tx *Tx) error) error { return s.Transition(ctx, fn) }
	for _, tc := range []struct {
		name string
		read func() error
		// grouped is a read whose own GROUP BY needs a temp b-tree whatever the index.
		grouped bool
	}{
		{name: "LatestEventsOf", read: func() error { _, err := s.LatestEventsOf(ctx, typ, ids); return err }},
		{name: "LastTaskEvent", read: func() error { _, err := s.LastTaskEvent(ctx, holderA, typ); return err }},
		{name: "TaskEventsOfType", read: func() error { _, err := s.TaskEventsOfType(ctx, holderA, typ); return err }},
		{name: "NudgeCounts", grouped: true, read: func() error { _, err := s.NudgeCounts(ctx, holderA); return err }},
		{name: "Tx.LastTaskEvent", read: func() error {
			return inTx(func(ctx context.Context, tx *Tx) error { _, err := tx.LastTaskEvent(ctx, holderA, typ); return err })
		}},
		{name: "Tx.TaskEventsOfType", read: func() error {
			return inTx(func(ctx context.Context, tx *Tx) error { _, err := tx.TaskEventsOfType(ctx, holderA, typ); return err })
		}},
		{name: "Tx.QueuedBy", read: func() error {
			return inTx(func(ctx context.Context, tx *Tx) error { _, err := tx.QueuedBy(ctx, holderA); return err })
		}},
	} {
		t.Run("SQ-48_"+tc.name+"_seeks_the_task_and_type", func(t *testing.T) {
			mu.Lock()
			seen = nil
			mu.Unlock()
			if err := tc.read(); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			queries := seen
			mu.Unlock()
			if len(queries) != 1 {
				t.Fatalf("captured %d reads by type, want 1: %q", len(queries), queries)
			}
			plan := strings.Join(queryPlan(ctx, t, s, queries[0]), "; ")
			if !strings.Contains(plan, typeIndexSeek) {
				t.Errorf("plan %q, want a search of %s", plan, typeIndexSeek)
			}
			if tc.grouped {
				plan = strings.ReplaceAll(plan, "USE TEMP B-TREE FOR GROUP BY", "")
			}
			if strings.Contains(plan, "SCAN") || strings.Contains(plan, "TEMP B-TREE") {
				t.Errorf("plan %q scans or sorts", plan)
			}
		})
	}
}

// Size of the page-read fixture.
const (
	pageTasks     = 20
	pageFewEvents = 10
	pageEvents    = 5000
)

// pageStore writes pageTasks open tasks, each with one gate_verdict and others events of another type, interleaved
// across the tasks, and returns a cold read-only store that counts its page reads.
func pageStore(t *testing.T, others int) (*Store, []model.TaskID) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	seed := openStore(t, path, clock.NewManual(t0))
	ids := make([]model.TaskID, pageTasks)
	names := make([]string, pageTasks)
	for i := range ids {
		names[i] = "page-" + string(rune('a'+i))
		ids[i] = model.TaskID(names[i])
	}
	createTasks(t, seed, names...)
	mustTx(t, seed, func(ctx context.Context, tx *Tx) error {
		// The merged event puts a type in the dictionary that the first task has no event of.
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: ids[1]}); err != nil {
			return err
		}
		for _, id := range ids {
			for _, typ := range []model.EventType{model.EventGateVerdict, model.EventHookStarted} {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: project, TaskID: id}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if _, err := seed.db.ExecContext(ctx, `
		WITH RECURSIVE n(i) AS (SELECT 2 UNION ALL SELECT i + 1 FROM n WHERE i < ?1)
		INSERT INTO events (type_id, project_id, task_id, run_no, at, detail)
		SELECT e.type_id, e.project_id, e.task_id, 0, e.at, 'filler event of a long-running task'
		FROM n CROSS JOIN events e
		WHERE e.type_id = (SELECT id FROM event_types WHERE name = ?2)`,
		others, string(model.EventHookStarted)); err != nil {
		t.Fatalf("seed the filler events: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, clock.NewManual(t0), ReadOnly(), WithPageCount())
	if err != nil {
		t.Fatal(err)
	}
	closeOnCleanup(t, s)
	return s, ids
}

// pagesOf returns the pages read reads from the file.
func pagesOf(t *testing.T, s *Store, read func() error) int64 {
	t.Helper()
	before := s.PageReads()
	if err := read(); err != nil {
		t.Fatal(err)
	}
	return s.PageReads() - before
}

// TestTaskTypePageReads covers SCENARIOS SQ-48: the cost of a read by task and type does not grow with the other
// events of the task.
func TestTaskTypePageReads(t *testing.T) {
	ctx := context.Background()
	latest := func(others int) int64 {
		s, ids := pageStore(t, others)
		return pagesOf(t, s, func() error {
			got, err := s.LatestEventsOf(ctx, model.EventGateVerdict, ids)
			if err == nil && len(got) != pageTasks {
				t.Errorf("LatestEventsOf = %d events, want %d", len(got), pageTasks)
			}
			return err
		})
	}
	t.Run("SQ-48_LatestEventsOf_costs_a_few_pages_per_task", func(t *testing.T) {
		few, many := latest(pageFewEvents), latest(pageEvents)
		t.Logf("PageReads: %d with %d other events per task, %d with %d", few, pageFewEvents, many, pageEvents)
		if few == 0 || many > few+3*pageTasks {
			t.Errorf("PageReads = %d with %d events, want at most %d + %d", many, pageEvents, few, 3*pageTasks)
		}
	})
	t.Run("SQ-48_LastTaskEvent_of_an_absent_type_reads_a_few_pages", func(t *testing.T) {
		s, ids := pageStore(t, pageEvents)
		got := pagesOf(t, s, func() error {
			if _, err := s.LastTaskEvent(ctx, ids[0], model.EventMerged); !errors.Is(err, ErrNotFound) {
				t.Errorf("LastTaskEvent = %v, want ErrNotFound", err)
			}
			return nil
		})
		t.Logf("PageReads: %d with %d events", got, pageEvents)
		if got == 0 || got > 8 {
			t.Errorf("PageReads = %d, want 1 to 8", got)
		}
	})
}

// statuslessConnector opens connections that hide sqlite.DBStatus.
type statuslessConnector struct{ driver.Connector }

type statuslessConn struct{ baseConn }

func (c statuslessConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return statuslessConn{conn.(baseConn)}, nil
}

// TestPageCount covers SCENARIOS SQ-49.
func TestPageCount(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T, opts ...Option) *Store {
		path := filepath.Join(t.TempDir(), "fanin.db")
		seed := openStore(t, path, clock.NewManual(t0))
		createTasks(t, seed, holderA)
		if err := seed.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := Open(ctx, path, clock.NewManual(t0), opts...)
		if err != nil {
			t.Fatal(err)
		}
		closeOnCleanup(t, s)
		return s
	}
	// reads runs one read on the writer, one on Reader() and one stats update, and returns what each added.
	reads := func(t *testing.T, s *Store) [3]int64 {
		// An empty page cache makes the writer read the file again.
		if _, err := s.db.ExecContext(ctx, "PRAGMA shrink_memory"); err != nil {
			t.Fatal(err)
		}
		return [3]int64{
			pagesOf(t, s, func() error { _, err := s.OpenTasks(ctx); return err }),
			pagesOf(t, s, func() error { _, err := s.Reader().OpenTasks(ctx); return err }),
			pagesOf(t, s, func() error { _, err := s.UpdateStats(ctx); return err }),
		}
	}

	t.Run("SQ-49_nothing_is_counted_without_the_option", func(t *testing.T) {
		s := open(t)
		reads(t, s)
		if got := s.PageReads(); got != 0 {
			t.Errorf("PageReads = %d, want 0", got)
		}
	})

	t.Run("SQ-49_the_writer,_the_read_pool_and_the_stats_reader_are_counted", func(t *testing.T) {
		s := open(t, WithPageCount())
		got := reads(t, s)
		for i, name := range []string{"writer", "Reader()", "UpdateStats"} {
			if got[i] <= 0 {
				t.Errorf("%s added %d pages, want more than 0", name, got[i])
			}
		}
		if n := s.readerCache.pageReads.Load(); n <= 0 {
			t.Errorf("the stats reader counted %d pages, want more than 0", n)
		}
	})

	t.Run("SQ-49_a_connection_without_DBStatus_fails_Open", func(t *testing.T) {
		statusless := func(c *openConfig) {
			c.wrap = func(base driver.Connector) driver.Connector { return statuslessConnector{base} }
		}
		s, err := Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0), WithPageCount(), statusless)
		if err == nil {
			closeOnCleanup(t, s)
		}
		if !errors.Is(err, ErrNoPageCount) || !strings.Contains(err.Error(), "store.statuslessConn") {
			t.Errorf("Open = %v, want ErrNoPageCount naming the driver connection", err)
		}
	})
}

// TestEventsTaskTypeMigration covers SCENARIOS SQ-48: a store from before gains the index and reads the same events.
func TestEventsTaskTypeMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, typeIndexMigration))
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	createTasks(t, old, holderA, holderB)
	want, err := old.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, clock.NewManual(t0))
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	closeOnCleanup(t, s)
	got, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(want, got); d != "" || len(got) == 0 {
		t.Errorf("events after the migration (%d, -want +got):\n%s", len(got), d)
	}
	var columns sql.NullString
	err = s.db.QueryRowContext(ctx, `SELECT group_concat(name) FROM pragma_index_info('events_task_type')`).Scan(&columns)
	if err != nil || columns.String != "task_id,type_id,seq" {
		t.Errorf("events_task_type columns = %q, %v; want task_id,type_id,seq", columns.String, err)
	}
}
