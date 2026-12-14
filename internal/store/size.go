package store

import (
	"context"
	"fmt"
	"os"
)

// SizeTables are the tables whose row count Size reports.
var SizeTables = []string{"events", "timers", "runs", "ci_heads", tableTelemetry, "tasks"}

// Size is how big the database is and how many rows its big tables hold.
type Size struct {
	PageSize, PageCount, FreelistCount int64
	// WALBytes is the size of the write-ahead log file; zero when there is none.
	WALBytes int64
	// Rows is the highest rowid per table in SizeTables: the row count as long as nothing was deleted from the end.
	Rows map[string]int64
}

// FileBytes is the size of the database file.
func (z Size) FileBytes() int64 { return z.PageSize * z.PageCount }

// FreeBytes is the part of the file the free list holds.
func (z Size) FreeBytes() int64 { return z.PageSize * z.FreelistCount }

// rowCountQuery reads the last rowid of table through the b-tree, never scanning it.
func rowCountQuery(table string) string {
	return `SELECT COALESCE(MAX(rowid), 0) FROM ` + table
}

// Size reads the page counts, the WAL size and the row counts on the reader connection, scanning no table
// (SCENARIOS OB-27).
func (s *Store) Size(ctx context.Context) (Size, error) {
	out := Size{Rows: make(map[string]int64, len(SizeTables))}
	for pragma, dst := range map[string]*int64{"page_size": &out.PageSize, "page_count": &out.PageCount,
		"freelist_count": &out.FreelistCount} {
		if err := s.reader.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(dst); err != nil {
			return Size{}, fmt.Errorf("store: read %s of %s: %w", pragma, s.path, err)
		}
	}
	if fi, err := os.Stat(s.path + "-wal"); err == nil {
		out.WALBytes = fi.Size()
	} else if !os.IsNotExist(err) {
		return Size{}, fmt.Errorf("store: size of the WAL of %s: %w", s.path, err)
	}
	for _, table := range SizeTables {
		var n int64
		if err := s.reader.QueryRowContext(ctx, rowCountQuery(table)).Scan(&n); err != nil {
			return Size{}, fmt.Errorf("store: count the rows of %s: %w", table, err)
		}
		out.Rows[table] = n
	}
	return out, nil
}

// TableBytes returns the bytes each table in SizeTables takes from dbstat. It walks every page of the tables, so
// only an operator's command calls it. ok is false when the driver build has no dbstat.
func (s *Store) TableBytes(ctx context.Context) (bytes map[string]int64, ok bool, err error) {
	var n int
	if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_module_list WHERE name = 'dbstat'`).Scan(&n); err != nil {
		return nil, false, fmt.Errorf("store: look for dbstat: %w", err)
	}
	if n == 0 {
		return nil, false, nil
	}
	bytes = make(map[string]int64, len(SizeTables))
	for _, table := range SizeTables {
		var b int64
		if err := s.reader.QueryRowContext(ctx, `SELECT COALESCE(SUM(pgsize), 0) FROM dbstat WHERE name = ?`, table).Scan(&b); err != nil {
			return nil, false, fmt.Errorf("store: read the bytes of %s: %w", table, err)
		}
		bytes[table] = b
	}
	return bytes, true, nil
}
