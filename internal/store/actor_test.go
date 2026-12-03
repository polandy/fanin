package store

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// TestEventActor: every event a command's transaction appends carries the actor of its context (SCENARIOS PA-2).
func TestEventActor(t *testing.T) {
	read := func(t *testing.T, s *Store) map[model.EventType]string {
		t.Helper()
		evs, err := s.EventsAfter(context.Background(), 0, 100)
		if err != nil {
			t.Fatalf("EventsAfter: %v", err)
		}
		got := map[model.EventType]string{}
		for _, ev := range evs {
			got[ev.Type] = ev.Actor
		}
		return got
	}
	t.Run("PA-2_events_of_a_transition_carry_the_context_actor", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := model.WithActor(context.Background(), "alice")
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			if _, err := tx.RequestPause(ctx, project); err != nil {
				return err
			}
			return tx.Resume(ctx, project)
		}); err != nil {
			t.Fatalf("Transition: %v", err)
		}
		got := read(t, s)
		if got[model.EventProjectPaused] != "alice" || got[model.EventProjectResumed] != "alice" {
			t.Errorf("actors = %v, want alice on both", got)
		}
	})
	t.Run("PA-2_events_without_an_actor_stay_empty", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.RequestPause(ctx, project)
			return err
		})
		if got := read(t, s); got[model.EventProjectPaused] != "" {
			t.Errorf("actor = %q, want empty", got[model.EventProjectPaused])
		}
	})
	t.Run("PA-2_events_of_one_task_carry_the_actor", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := model.WithActor(context.Background(), model.ActorOwner)
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.CreateTask(ctx, task("t1"))
		}); err != nil {
			t.Fatalf("Transition: %v", err)
		}
		evs, err := s.Events(context.Background(), "t1")
		if err != nil || len(evs) == 0 {
			t.Fatalf("Events = %v, %v", evs, err)
		}
		if evs[0].Actor != model.ActorOwner {
			t.Errorf("actor = %q, want %q", evs[0].Actor, model.ActorOwner)
		}
	})
}
