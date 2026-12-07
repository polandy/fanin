package store

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// TestSizeOB27 see SCENARIOS OB-27: Size reports pages, free pages, the WAL and the row count of the big tables.
func TestSizeOB27(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task("t1")); err != nil {
			return err
		}
		for range 3 {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskState, Project: project, TaskID: "t1", Detail: "x"}); err != nil {
				return err
			}
		}
		return nil
	})
	got, err := s.Size(ctx)
	if err != nil {
		t.Fatalf("Size: %v", err)
	}
	if got.PageSize <= 0 || got.PageCount <= 0 || got.FreelistCount < 0 {
		t.Errorf("Size = %+v, want a positive page size and count", got)
	}
	if got.FileBytes() != got.PageSize*got.PageCount {
		t.Errorf("FileBytes = %d, want page size times count", got.FileBytes())
	}
	if wal, err := os.Stat(s.path + "-wal"); err == nil && got.WALBytes != wal.Size() {
		t.Errorf("WALBytes = %d, want the file's %d", got.WALBytes, wal.Size())
	}
	if got.Rows["events"] < 3 || got.Rows["tasks"] != 1 {
		t.Errorf("Rows = %v, want events >= 3 and tasks 1", got.Rows)
	}
	for _, table := range SizeTables {
		if _, ok := got.Rows[table]; !ok {
			t.Errorf("Rows lack table %q: %v", table, got.Rows)
		}
	}
}

// TestSizeNoScanOB27 see SCENARIOS OB-27: the row count of a table never scans it.
func TestSizeNoScanOB27(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	for _, table := range SizeTables {
		for _, detail := range queryPlan(ctx, t, s, rowCountQuery(table)) {
			if strings.HasPrefix(detail, "SCAN") {
				t.Errorf("row count of %s plans %q, want no full scan", table, detail)
			}
		}
	}
}

// TestTableBytesOB27 see SCENARIOS OB-27: bytes per table come from dbstat, or are left out when the build lacks it.
func TestTableBytesOB27(t *testing.T) {
	s, _ := newStore(t)
	got, ok, err := s.TableBytes(context.Background())
	if err != nil {
		t.Fatalf("TableBytes: %v", err)
	}
	if ok && got["events"] <= 0 {
		t.Errorf("TableBytes = %v, want events > 0 when dbstat answers", got)
	}
	if !ok && len(got) != 0 {
		t.Errorf("TableBytes = %v, want none without dbstat", got)
	}
}
