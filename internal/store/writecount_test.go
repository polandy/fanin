package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// see SCENARIOS AC-18: WriteCount moves on every committed write, with or without an event, also through the
// read view; a rolled-back transition leaves it.
func TestAC18WriteCount(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	view := s.Reader()
	start := view.WriteCount()
	if err := s.AcquireLock(ctx, LockRequest{Project: project, Holder: "h1", Lease: time.Hour}); err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	if got := view.WriteCount(); got <= start {
		t.Fatalf("WriteCount = %d after a lock, want more than %d", got, start)
	}
	locked := view.WriteCount()
	boom := errors.New("boom")
	if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("Transition = %v, want boom", err)
	}
	if got := view.WriteCount(); got != locked {
		t.Errorf("WriteCount = %d after a rollback, want %d", got, locked)
	}
}
