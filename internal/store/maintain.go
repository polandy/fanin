package store

import (
	"context"
	"fmt"
	"os"
)

// Storage maintenance limits (SCENARIOS SQ-29 to SQ-32).
const (
	// JournalSizeLimit is the size the WAL file is cut back to after a checkpoint, in bytes.
	JournalSizeLimit = 64 << 20
	// VacuumPageCap is the most pages one pass hands back to the file system.
	VacuumPageCap = 2000
	// VacuumFreelistMin is the freelist length above which a pass runs incremental_vacuum.
	VacuumFreelistMin = 1000
	// WALCheckpointMin is the WAL size below which a pass leaves the checkpoint to SQLite's automatic one, in bytes.
	WALCheckpointMin = 1 << 20
)

// The values of PRAGMA auto_vacuum.
const (
	// AutoVacuumNone is a database whose freed pages stay in the file until compactOnce rewrites it.
	AutoVacuumNone = 0
	// AutoVacuumIncremental is a database that gives freed pages back through incremental_vacuum.
	AutoVacuumIncremental = 2
)

// Maintenance is what one storage maintenance pass did.
type Maintenance struct {
	// WALBefore and WALAfter are the size of the -wal file around the checkpoint, in bytes.
	WALBefore, WALAfter int64
	// Busy is set when a reader kept the checkpoint from truncating the WAL; the caller retries later.
	Busy bool
	// PagesFreed is how many pages incremental_vacuum gave back; 0 when it did not run.
	PagesFreed int64
	// Freelist is the freelist length after the pass.
	Freelist int64
	// AutoVacuum is the database's auto_vacuum mode.
	AutoVacuum int
}

type openLimits struct {
	vacuumCap, vacuumMin int64
	checkpointBusy       int64
	walMin               int64
}

// WithMaintenanceLimits sets the page cap and the freelist threshold of Maintain, the busy timeout of its
// checkpoint in milliseconds and the WAL size below which it skips the checkpoint; for tests.
func WithMaintenanceLimits(pageCap, freelistMin, checkpointBusyMS, walMin int64) Option {
	return func(c *openConfig) {
		c.limits = openLimits{vacuumCap: pageCap, vacuumMin: freelistMin, checkpointBusy: checkpointBusyMS, walMin: walMin}
	}
}

// Maintain checkpoints and truncates the WAL on its own connection, so a reader that blocks it never holds the
// store's connection, then gives up to VacuumPageCap freed pages back when the freelist is above
// VacuumFreelistMin. Call it outside a Transition. A checkpoint a reader blocks is Busy, not an error.
func (s *Store) Maintain(ctx context.Context) (Maintenance, error) {
	var m Maintenance
	if s.readOnly {
		return m, fmt.Errorf("%w: maintenance on a read-only store", ErrInvalid)
	}
	m.WALBefore = fileSize(s.path + walSuffix)
	m.WALAfter = m.WALBefore
	if m.WALBefore >= s.limits.walMin {
		var busy, logFrames, checkpointed int64
		if err := s.maint.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
			return m, fmt.Errorf("store: checkpoint the WAL of %s: %w", s.path, err)
		}
		m.Busy = busy != 0
		m.WALAfter = fileSize(s.path + walSuffix)
	}
	mode, err := s.pragmaInt(ctx, "auto_vacuum")
	if err != nil {
		return m, err
	}
	m.AutoVacuum = int(mode)
	if m.Freelist, err = s.pragmaInt(ctx, "freelist_count"); err != nil {
		return m, err
	}
	if m.AutoVacuum == AutoVacuumIncremental && m.Freelist > s.limits.vacuumMin {
		if _, err := s.exec(ctx, "Maintain", fmt.Sprintf("PRAGMA incremental_vacuum(%d)", s.limits.vacuumCap)); err != nil {
			return m, fmt.Errorf("store: incremental vacuum of %s: %w", s.path, err)
		}
		left, err := s.pragmaInt(ctx, "freelist_count")
		if err != nil {
			return m, err
		}
		m.PagesFreed, m.Freelist = m.Freelist-left, left
	}
	return m, nil
}

// AutoVacuum reports the auto_vacuum mode of the database: AutoVacuumNone until a start compacted the file.
func (s *Store) AutoVacuum(ctx context.Context) (int, error) {
	n, err := s.pragmaInt(ctx, "auto_vacuum")
	return int(n), err
}

const walSuffix = "-wal"

func (s *Store) pragmaInt(ctx context.Context, name string) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, "PRAGMA "+name).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: read PRAGMA %s of %s: %w", name, s.path, err)
	}
	return n, nil
}

// fileSize is the size of path, 0 when it does not exist.
func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}
