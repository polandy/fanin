package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

// stringColumn reads a one-column query.
func stringColumn(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	out, err := scanAll(rows, func(sc scanner) (v string, err error) { return v, sc.Scan(&v) })
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return out
}

// editFile runs the statements on one raw connection, so a PRAGMA holds for the next statement.
func editFile(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db := rawDB(t, path)
	db.SetMaxOpenConns(1)
	for _, q := range stmts {
		mustExec(t, db, q)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// freePages are statements that leave 100 free pages in the file.
var freePages = []string{
	"CREATE TABLE junk(b BLOB)",
	"INSERT INTO junk WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i < 100) SELECT randomblob(4000) FROM c",
	"DELETE FROM junk",
}

// modeZeroFile is a store file of an older build: auto_vacuum 0, free pages and decisions with rowid gaps.
func modeZeroFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fanin.db")
	seedFresh(t, path)
	editFile(t, path, append([]string{"PRAGMA auto_vacuum = 0", "VACUUM",
		`INSERT INTO decisions (id, task_id, run_id, project, question, options, chosen, why, state, decided_at)
			SELECT value, 't1', 'r1', 'proj-a', 'q', '[]', 0, 'w', 'confirmed', 5 FROM json_each('["d9","x1","d2","x2","d7","d1"]')`,
		"DELETE FROM decisions WHERE id LIKE 'x%'"}, freePages...)...)
	requireMode(t, path, "0")
	return path
}

// requireMode checks the auto_vacuum mode the file keeps, on a connection of its own.
func requireMode(t *testing.T, path, want string) {
	t.Helper()
	if d := cmp.Diff([]string{want}, stringColumn(t, rawDB(t, path), "PRAGMA auto_vacuum")); d != "" {
		t.Errorf("auto_vacuum (-want +got):\n%s", d)
	}
}

// dump reads every row of every table as text.
func dump(t *testing.T, path string) map[string][]string {
	t.Helper()
	db, out := rawDB(t, path), map[string][]string{}
	for _, table := range stringColumn(t, db, "SELECT name FROM sqlite_master WHERE type = 'table'") {
		cols := stringColumn(t, db, `SELECT 'quote("' || name || '")' FROM pragma_table_info('`+table+`')`)
		out[table] = stringColumn(t, db, "SELECT "+strings.Join(cols, " || ',' || ")+` FROM "`+table+`"`)
	}
	return out
}

func openLogged(t *testing.T, path string, clk clock.Clock, opts ...Option) (*Store, string) {
	t.Helper()
	var logs bytes.Buffer
	opts = append(opts, WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	s, err := Open(t.Context(), path, clk, opts...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closeOnCleanup(t, s)
	return s, logs.String()
}

func fileBytes(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

// TestCompactOnce covers SCENARIOS SQ-54.
func TestCompactOnce(t *testing.T) {
	const byRowid = "SELECT id FROM decisions ORDER BY decided_at, rowid"
	inOrder := []string{"d9", "d2", "d7", "d1"}

	for _, tc := range []struct {
		name, mode string
		opt        Option
		logs       []string // parts of the log; none means that no compaction line is logged
	}{
		{"SQ-54_rowid_order_kept", "2", WithFreeSpace(func(string) (uint64, error) { return math.MaxInt64, nil }),
			[]string{"store: compacted"}},
		{"SQ-54_read_only_never", "0", ReadOnly(), nil},
		{"SQ-54_no_space_skips", "0", WithFreeSpace(func(string) (uint64, error) { return 1, nil }),
			[]string{"store: compaction skipped", "need=", "free=1 ", "dir=", "error="}},
		{"SQ-54_probe_unreadable_skips", "0", WithFreeSpace(func(string) (uint64, error) { return 0, errors.New("probe broke") }),
			[]string{"store: compaction skipped", "probe broke"}},
		{"SQ-54_failed_statement_is_a_warning", "0", WithWriteHook(func(int, string) error { return errors.New("disk broke") }),
			[]string{"store: compaction failed", "disk broke"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := modeZeroFile(t)
			s, logs := openLogged(t, path, clock.NewManual(t0), tc.opt)
			for _, part := range tc.logs {
				if !strings.Contains(logs, part) {
					t.Errorf("log misses %q:\n%s", part, logs)
				}
			}
			if tc.logs == nil && strings.Contains(logs, "store: compact") {
				t.Errorf("want no compaction line:\n%s", logs)
			}
			if d := cmp.Diff(inOrder, stringColumn(t, s.db, byRowid)); d != "" {
				t.Errorf("decisions by rowid (-want +got):\n%s", d)
			}
			requireMode(t, path, tc.mode)
		})
	}

	t.Run("SQ-54_mode0_is_compacted", func(t *testing.T) {
		path, clk := modeZeroFile(t), clock.NewManual(t0)
		size, rows := fileBytes(t, path), dump(t, path)
		_, logs := openLogged(t, path, clk, WithWriteHook(func(int, string) error { clk.Advance(time.Second); return nil }))
		after := fileBytes(t, path)
		if want := fmt.Sprintf("bytes_before=%d bytes_after=%d seconds=4\n", size, after); after >= size || !strings.Contains(logs, want) {
			t.Errorf("file has %d bytes, %d before; want fewer and the log line %q:\n%s", after, size, want, logs)
		}
		requireMode(t, path, "2")
		if d := cmp.Diff([]string{"ok"}, stringColumn(t, rawDB(t, path), "PRAGMA integrity_check")); d != "" {
			t.Errorf("integrity_check (-want +got):\n%s", d)
		}
		if d := cmp.Diff(rows, dump(t, path)); d != "" {
			t.Errorf("rows (-before +after):\n%s", d)
		}
	})

	t.Run("SQ-54_second_open_does_nothing", func(t *testing.T) {
		path := modeZeroFile(t)
		for i, want := range []bool{true, false} {
			s, logs := openLogged(t, path, clock.NewManual(t0))
			if got := strings.Contains(logs, "store: compact"); got != want {
				t.Errorf("open %d logged a compaction: %v, want %v:\n%s", i+1, got, want, logs)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("SQ-54_incremental_is_left", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		seedFresh(t, path)
		editFile(t, path, freePages...)
		pages := stringColumn(t, rawDB(t, path), "PRAGMA page_count")
		var ops []string
		s, _ := openLogged(t, path, clock.NewManual(t0), WithWriteHook(func(_ int, op string) error { ops = append(ops, op); return nil }))
		if d := cmp.Diff(pages, stringColumn(t, s.db, "PRAGMA page_count")); d != "" {
			t.Errorf("page_count (-before +after):\n%s", d)
		}
		createTasks(t, s, "t1")
		if len(ops) != 1 || !strings.HasPrefix(ops[0], "Transition(") {
			t.Errorf("writes = %v, want only the one after the open", ops)
		}
	})

	t.Run("SQ-54_canceled_context_is_an_error", func(t *testing.T) {
		path := modeZeroFile(t)
		ctx, cancel := context.WithCancel(t.Context())
		_, err := Open(ctx, path, clock.NewManual(t0), WithFreeSpace(func(string) (uint64, error) {
			cancel()
			return math.MaxInt64, nil
		}))
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Open = %v, want context.Canceled", err)
		}
		requireMode(t, path, "0")
	})
}
