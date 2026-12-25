package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/polandy/fanin/internal/clock"
)

// countRows reads every row of q through tx and returns how many there were.
func countRows(ctx context.Context, t *testing.T, tx *sql.Tx, q string) int {
	t.Helper()
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err below reports the read
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows of %q: %v", q, err)
	}
	return n
}

func TestStmtCache(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T) *Store {
		return openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
	}
	const three = `SELECT value FROM (SELECT 1 AS value UNION ALL SELECT 2 UNION ALL SELECT 3)`

	t.Run("SQ-1_a_repeated_query_is_prepared_once", func(t *testing.T) {
		s := open(t)
		before := s.cache.prepares.Load()
		for range 3 {
			var n int
			if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE project = ?`, project).Scan(&n); err != nil {
				t.Fatalf("query: %v", err)
			}
		}
		if got := s.cache.prepares.Load() - before; got != 1 {
			t.Errorf("prepares = %d, want 1: the statement is kept for the next call", got)
		}
	})

	t.Run("SQ-1_a_query_run_again_while_its_rows_are_open_reads_both", func(t *testing.T) {
		s := open(t)
		err := s.inTx(ctx, named("test"), nil, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(ctx, three)
			if err != nil {
				return err
			}
			defer rows.Close() //nolint:errcheck // rows.Err below reports the read
			outer := 0
			for rows.Next() {
				if outer++; outer > 3 {
					t.Error("outer rows restarted: the inner run reset the open statement")
					break
				}
				if inner := countRows(ctx, t, tx, three); inner != 3 {
					t.Errorf("inner rows = %d, want 3", inner)
				}
			}
			if outer != 3 {
				t.Errorf("outer rows = %d, want 3: the inner run must not reset the open statement", outer)
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatalf("inTx: %v", err)
		}
	})

	t.Run("SQ-1_a_multi_statement_exec_runs_every_statement", func(t *testing.T) {
		s := open(t)
		if _, err := s.db.ExecContext(ctx, `CREATE TEMP TABLE a(x); CREATE TEMP TABLE b(x); INSERT INTO b VALUES (7);`); err != nil {
			t.Fatalf("exec: %v", err)
		}
		var x int
		if err := s.db.QueryRowContext(ctx, `SELECT x FROM b`).Scan(&x); err != nil || x != 7 {
			t.Errorf("x = %d, %v; want 7: every statement of the exec ran", x, err)
		}
	})

	t.Run("SQ-1_a_statement_that_does_not_prepare_is_an_error_and_not_kept", func(t *testing.T) {
		s := open(t)
		before := s.cache.prepares.Load()
		for range 2 {
			if _, err := s.db.ExecContext(ctx, `SELEC 1`); err == nil {
				t.Fatal("exec of a malformed statement succeeded, want an error")
			}
		}
		if got := s.cache.prepares.Load() - before; got != 0 {
			t.Errorf("prepares = %d, want 0", got)
		}
	})

	t.Run("SQ-1_past_the_bound_every_query_still_answers", func(t *testing.T) {
		s := open(t)
		before := s.cache.prepares.Load()
		for i := range maxCachedStmts + 5 {
			var n int
			if err := s.db.QueryRowContext(ctx, `SELECT `+strconv.Itoa(i)).Scan(&n); err != nil || n != i {
				t.Fatalf("SELECT %d = %d, %v", i, n, err)
			}
		}
		if got := s.cache.prepares.Load() - before; got > maxCachedStmts {
			t.Errorf("prepares = %d, want at most %d kept", got, maxCachedStmts)
		}
	})

	t.Run("SQ-1_close_finalizes_the_kept_statements", func(t *testing.T) {
		s, err := Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM tasks`).Scan(new(int)); err != nil {
			t.Fatalf("query: %v", err)
		}
		if s.cache.prepares.Load() == 0 {
			t.Fatal("no statement kept, want one: the close below must finalize it")
		}
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v, want nil with kept statements", err)
		}
	})
}
