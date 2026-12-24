package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// CompactSpaceFactor is the free space in database sizes a VACUUM needs: a temp copy and the WAL.
const CompactSpaceFactor = 2

// compactOnce rewrites a database of an older build (auto_vacuum none) into incremental mode, which also gives its
// free pages back (SCENARIOS SQ-54). It is housekeeping: too little space or a failed statement is logged and leaves
// the file as it was, for the next start to try again. Only an ended ctx is an error.
func (s *Store) compactOnce(ctx context.Context) error {
	mode, err := s.AutoVacuum(ctx)
	if err == nil && mode != AutoVacuumNone {
		return nil
	}
	var before, after int64
	start := s.clock.Now()
	if err == nil {
		before, err = s.dbSize()
	}
	if err == nil {
		if !s.compactSpace(ctx, before) {
			return ctxEnded(ctx)
		}
		after, err = s.compact(ctx)
	}
	if err != nil {
		if ended := ctxEnded(ctx); ended != nil {
			return ended
		}
		s.log.WarnContext(ctx, "store: compaction failed", "error", err)
		return nil
	}
	s.log.InfoContext(ctx, "store: compacted", "bytes_before", before, "bytes_after", after,
		"seconds", s.clock.Now().Sub(start).Seconds())
	return nil
}

// ctxEnded is the error of a compaction whose ctx ended, nil while ctx is live.
func ctxEnded(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("store: compaction stopped: %w", err)
	}
	return nil
}

// compactSpace reports whether the store's directory has room to compact a file of size bytes, and logs when not.
func (s *Store) compactSpace(ctx context.Context, size int64) bool {
	dir := filepath.Dir(s.path)
	need := CompactSpaceFactor*uint64(size) + BackupMarginBytes
	free, err := s.freeSpace(dir)
	if err == nil && free < need {
		err = fmt.Errorf("%s has %d bytes free, the compaction needs %d; free disk space there, then restart", dir, free, need)
	}
	if err != nil {
		s.log.WarnContext(ctx, "store: compaction skipped", "need", need, "free", free, "dir", dir, "error", err)
		return false
	}
	return true
}

// compact switches the file to incremental mode and returns its new size; a busy checkpoint is no error.
func (s *Store) compact(ctx context.Context) (int64, error) {
	const checkpoint = "PRAGMA wal_checkpoint(TRUNCATE)"
	for _, stmt := range []string{checkpoint, fmt.Sprintf("PRAGMA auto_vacuum = %d", AutoVacuumIncremental), "VACUUM", checkpoint} {
		if _, err := s.exec(ctx, "compactOnce", stmt); err != nil {
			return 0, fmt.Errorf("store: %s on %s: %w", stmt, s.path, err)
		}
	}
	mode, err := s.AutoVacuum(ctx)
	if err != nil {
		return 0, err
	}
	if mode != AutoVacuumIncremental {
		return 0, fmt.Errorf("store: auto_vacuum of %s is %d after the VACUUM, want %d; restart to try again", s.path, mode, AutoVacuumIncremental)
	}
	return s.dbSize()
}

// dbSize is the size of the database file without its WAL.
func (s *Store) dbSize() (int64, error) {
	fi, err := os.Stat(s.path)
	if err != nil {
		return 0, fmt.Errorf("store: size of %s: %w", s.path, err)
	}
	return fi.Size(), nil
}
