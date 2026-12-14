package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtail"
)

const (
	// tailFileMigration is the schema version that drops runs.tail; Open writes the live tails out before it.
	tailFileMigration = 88
	// tailColumnMigration is the first schema version with runs.tail.
	tailColumnMigration = 5
)

// exportLiveTails writes the stored tail of every live run whose run directory exists below runsDir into its tail
// file; a run without a directory has nothing to show and is skipped (SCENARIOS SQ-43).
func (s *Store) exportLiveTails(ctx context.Context, runsDir string) error {
	var live []any
	for _, st := range model.AllRunStates {
		if !st.Terminal() {
			live = append(live, string(st))
		}
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(live)), ", ")
	rows, err := s.db.QueryContext(ctx, `SELECT id, tail FROM runs WHERE tail <> '' AND state IN (`+marks+`)`, live...)
	if err != nil {
		return fmt.Errorf("store: read the live run tails: %w", err)
	}
	type row struct{ id, tail string }
	tails, err := scanAll(rows, func(sc scanner) (row, error) {
		var r row
		return r, sc.Scan(&r.id, &r.tail)
	})
	if err != nil {
		return fmt.Errorf("store: read the live run tails: %w", err)
	}
	for _, r := range tails {
		dir := runtail.RunDir(runsDir, model.RunID(r.id))
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := runtail.Write(dir, r.tail); err != nil {
			return fmt.Errorf("store: write the tail of live run %q: %w; make %s a writable directory or remove it, "+
				"then open the store again", r.id, err, dir)
		}
	}
	return nil
}
