package store

import (
	"errors"
	"fmt"
)

// OnLockWait sets fn to be called each time WaitLock blocks; set it before the first WaitLock.
func (s *Store) OnLockWait(fn func()) { s.waiting = fn }

// Close closes the database.
func (s *Store) Close() error {
	var rerr error
	if s.reads != nil {
		rerr = s.reads.Close()
	}
	if s.reader != s.db {
		rerr = errors.Join(rerr, s.reader.Close())
	}
	if s.maint != s.db {
		rerr = errors.Join(rerr, s.maint.Close())
	}
	if err := errors.Join(s.db.Close(), rerr); err != nil {
		return fmt.Errorf("store: close: %w", err)
	}
	return nil
}
