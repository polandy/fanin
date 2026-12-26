package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/polandy/fanin/internal/clock"
)

func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func mustExec(t *testing.T, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, q string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), q); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func openLimited(t *testing.T, pageCap, min int64) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fanin.db")
	seedFresh(t, path)
	s, err := Open(t.Context(), path, clock.NewManual(t0), WithMaintenanceLimits(pageCap, min, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	closeOnCleanup(t, s)
	return s, path
}

// see SCENARIOS SQ-29
func TestStoragePragmas(t *testing.T) {
	t.Run("SQ-29_a_new_database_is_incremental_and_the_writer_caps_the_wal", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "new.db")
		s, err := Open(t.Context(), path, clock.NewManual(t0))
		if err != nil {
			t.Fatal(err)
		}
		closeOnCleanup(t, s)
		if got, err := s.AutoVacuum(t.Context()); err != nil || got != AutoVacuumIncremental {
			t.Errorf("auto_vacuum = %d, %v; want %d", got, err, AutoVacuumIncremental)
		}
		var limit int64
		if err := s.db.QueryRowContext(t.Context(), "PRAGMA journal_size_limit").Scan(&limit); err != nil || limit != JournalSizeLimit {
			t.Errorf("journal_size_limit = %d, %v; want %d", limit, err, JournalSizeLimit)
		}
	})

	t.Run("SQ-29_a_database_that_could_not_be_compacted_keeps_mode_0_and_a_pass_vacuums_nothing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "old.db")
		old := rawDB(t, path)
		mustExec(t, old, "CREATE TABLE junk(b BLOB)")
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := Open(t.Context(), path, clock.NewManual(t0), WithMaintenanceLimits(5, 0, 0, 0),
			WithFreeSpace(func(string) (uint64, error) { return 0, nil }))
		if err != nil {
			t.Fatal(err)
		}
		closeOnCleanup(t, s)
		mustExec(t, s.db, "INSERT INTO junk SELECT randomblob(4000) FROM (WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i < 50) SELECT i FROM c)")
		mustExec(t, s.db, "DELETE FROM junk")
		m, err := s.Maintain(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if m.AutoVacuum != AutoVacuumNone || m.PagesFreed != 0 || m.Freelist == 0 {
			t.Errorf("pass = %+v; want mode 0, nothing freed, freelist kept", m)
		}
	})
}

// see SCENARIOS SQ-30
func TestWALCheckpoint(t *testing.T) {
	t.Run("SQ-30_a_held_reader_makes_the_checkpoint_busy_and_the_next_pass_truncates", func(t *testing.T) {
		s, path := openLimited(t, VacuumPageCap, VacuumFreelistMin)
		mustExec(t, s.db, "CREATE TABLE junk(b BLOB)")
		reader := rawDB(t, path)
		rtx, err := reader.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := rtx.QueryRowContext(t.Context(), "SELECT count(*) FROM junk").Scan(&n); err != nil {
			t.Fatal(err)
		}
		mustExec(t, s.db, "INSERT INTO junk VALUES (randomblob(4000))")
		m, err := s.Maintain(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !m.Busy || m.WALAfter == 0 {
			t.Errorf("pass with a reader = %+v; want busy and the WAL kept", m)
		}
		if err := rtx.Commit(); err != nil {
			t.Fatal(err)
		}
		m, err = s.Maintain(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if m.Busy || m.WALAfter != 0 {
			t.Errorf("pass after the reader = %+v; want not busy and an empty WAL", m)
		}
		if fi, err := os.Stat(path + "-wal"); err != nil || fi.Size() != 0 {
			t.Errorf("wal file = %v, %v; want size 0", fi, err)
		}
	})
}

// see SCENARIOS SQ-31
func TestIncrementalVacuum(t *testing.T) {
	const pageCap, threshold = 5, 10
	fill := func(t *testing.T, s *Store, rows int) {
		t.Helper()
		mustExec(t, s.db, "CREATE TABLE junk(b BLOB)")
		mustExec(t, s.db, "WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i < "+strconv.Itoa(rows)+
			") INSERT INTO junk SELECT randomblob(4000) FROM c")
		mustExec(t, s.db, "DELETE FROM junk")
	}
	t.Run("SQ-31_a_pass_gives_back_at_most_the_cap", func(t *testing.T) {
		s, _ := openLimited(t, pageCap, threshold)
		fill(t, s, 100)
		before, err := s.pragmaInt(t.Context(), "freelist_count")
		if err != nil || before <= threshold {
			t.Fatalf("freelist = %d, %v; want above %d", before, err, threshold)
		}
		m, err := s.Maintain(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if m.PagesFreed != pageCap || m.Freelist != before-pageCap {
			t.Errorf("pass = %+v; want %d pages freed and freelist %d", m, pageCap, before-pageCap)
		}
	})
	t.Run("SQ-31_a_freelist_at_or_below_the_threshold_is_left_alone", func(t *testing.T) {
		s, _ := openLimited(t, pageCap, 1<<20)
		fill(t, s, 20)
		m, err := s.Maintain(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if m.PagesFreed != 0 || m.Freelist == 0 {
			t.Errorf("pass = %+v; want nothing freed", m)
		}
	})
}
