package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const permRun model.RunID = "t1-r1"

// TestRunPermissionMode covers SCENARIOS PM-18 and PM-15: the run_started event records the mode, an event without
// it reads as auto, and the denial count is the run's permission_denied events.
func TestRunPermissionMode(t *testing.T) {
	ctx := context.Background()
	seed := func(t *testing.T, mode model.PermissionMode) *Store {
		t.Helper()
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: permRun, TaskID: "t1", Number: 1, PermissionMode: mode})
		})
		return s
	}
	for _, tc := range []struct {
		name string
		mode model.PermissionMode
		want model.PermissionMode
	}{
		{"PM-18_dontAsk_is_recorded", model.PermissionDontAsk, model.PermissionDontAsk},
		{"PM-18_auto_is_recorded", model.PermissionAuto, model.PermissionAuto},
		{"PM-18_a_run_started_without_the_mode_reads_as_auto", "", model.PermissionAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := seed(t, tc.mode)
			if got, err := s.RunPermissionMode(ctx, permRun); err != nil || got != tc.want {
				t.Errorf("RunPermissionMode = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	t.Run("PM-18_a_run_without_run_started_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.RunPermissionMode(ctx, "t9-r1"); !errors.Is(err, ErrNotFound) {
			t.Errorf("RunPermissionMode = %v; want ErrNotFound", err)
		}
	})
	t.Run("PM-18_an_unknown_mode_is_never_written", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: permRun, TaskID: "t1", Number: 1, PermissionMode: "bypassPermissions"})
		})
		if !errors.Is(err, model.ErrInvalidAttrs) {
			t.Fatalf("CreateRun = %v; want ErrInvalidAttrs", err)
		}
	})
	t.Run("PM-18_a_stored_unknown_mode_is_corrupt", func(t *testing.T) {
		s := seed(t, model.PermissionAuto)
		if _, err := s.db.ExecContext(ctx, `UPDATE events SET attrs = '{"permission_mode":"bypassPermissions"}'
			WHERE type_id = `+typeID, string(model.EventRunStarted)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RunPermissionMode(ctx, permRun); !errors.Is(err, ErrCorrupt) {
			t.Errorf("RunPermissionMode = %v; want ErrCorrupt", err)
		}
	})
	t.Run("PM-15_each_denial_counts", func(t *testing.T) {
		s := seed(t, model.PermissionDontAsk)
		for range model.ObservationEventLimit + 1 {
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPermissionDenied, Project: project, TaskID: "t1",
					RunID: permRun, Detail: "Bash: make deploy"})
				return err
			})
		}
		if evs, err := s.runEvents(ctx, permRun, model.EventPermissionDenied); err != nil ||
			len(evs) != model.ObservationEventLimit+1 {
			t.Errorf("permission_denied events = %d, %v; want %d", len(evs), err, model.ObservationEventLimit+1)
		}
	})
}
