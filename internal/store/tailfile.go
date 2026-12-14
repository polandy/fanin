package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

const (
	// tailFileMigration is the schema version that drops runs.tail; Open writes the live tails out before it.
	tailFileMigration = 89
	// tailColumnMigration is the first schema version with runs.tail.
	tailColumnMigration = 5
)

// ErrNoTailKeeper is a migration past runs.tail with live tails and no WithTailKeeper to write them out.
var ErrNoTailKeeper = errors.New("store: live run tails and no tail keeper")

// TailKeeper writes the pane tail of a live run outside the store (runtail.Keeper).
type TailKeeper func(run model.RunID, tail string) error

// WithTailKeeper sets where Open writes the live run tails before the migration that drops runs.tail (SQ-43).
func WithTailKeeper(keep TailKeeper) Option { return func(c *openConfig) { c.keepTail = keep } }

// exportLiveTails hands the stored tail of every live run to the tail keeper (SCENARIOS SQ-43).
func (s *Store) exportLiveTails(ctx context.Context) error {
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
	if len(tails) > 0 && s.keepTail == nil {
		return fmt.Errorf("%w: %d live runs hold a tail; let fanind open the store for this upgrade", ErrNoTailKeeper,
			len(tails))
	}
	for _, r := range tails {
		if err := s.keepTail(model.RunID(r.id), r.tail); err != nil {
			return fmt.Errorf("store: write out the tail of live run %q: %w", r.id, err)
		}
	}
	return nil
}
