package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// TestDaemonEventCR1 covers SCENARIOS CR-1: a daemon event (config_reloaded) belongs to no project and is stored
// as such; every other event still needs one.
func TestDaemonEventCR1(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	var seq int64
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		seq, err = tx.AppendEvent(ctx, model.Event{Type: model.EventConfigReloaded, Detail: "live: hosts"})
		return err
	})
	got, err := s.EventsAfter(ctx, seq-1, 10)
	if err != nil || len(got) != 1 || got[0].Project != "" || got[0].Detail != "live: hosts" {
		t.Errorf("EventsAfter = %+v, %v; want the daemon event without a project", got, err)
	}
	err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventNotified, TaskID: "t1"})
		return err
	})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("AppendEvent(notified without project) = %v, want ErrInvalid", err)
	}
}
