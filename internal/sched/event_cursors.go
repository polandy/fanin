package sched

import (
	"context"
	"fmt"
)

// cursorChanges returns the project cursors that differ from the stored ones.
func (s *Scheduler) cursorChanges() map[string]int64 {
	out := map[string]int64{}
	for name, seq := range s.cursors {
		if saved, ok := s.savedCursors[name]; !ok || saved != seq {
			out[name] = seq
		}
	}
	return out
}

// saveCursors stores the project cursors that moved since the last write.
func (s *Scheduler) saveCursors(ctx context.Context) error {
	cursors := s.cursorChanges()
	if len(cursors) == 0 {
		return nil
	}
	if err := s.d.Store.SaveEventCursors(ctx, cursors); err != nil {
		return fmt.Errorf("sched: write the event cursors: %w", err)
	}
	for project, seq := range cursors {
		s.savedCursors[project] = seq
	}
	return nil
}
