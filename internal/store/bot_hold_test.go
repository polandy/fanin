package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	botSquash  = "SQUASH"
	botProject = "beta"
	botMerge   = "MERGE"
	botRebase  = "REBASE"
)

// see SCENARIOS MG-38
func TestBotHolds(t *testing.T) {
	ctx := context.Background()
	subject, empty := "build: bump x", ""
	first := BotHold{Project: cursorAlpha, PR: 7, Method: botSquash, Subject: &subject, Body: &empty}
	save := func(t *testing.T, s *Store, hs ...BotHold) {
		t.Helper()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, h := range hs {
				if err := tx.SaveBotHold(ctx, h); err != nil {
					return err
				}
			}
			return nil
		})
	}
	read := func(t *testing.T, s *Store, project string) []BotHold {
		t.Helper()
		got, err := s.BotHolds(ctx, project)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	t.Run("MG-38_a_setting_is_read_back_exactly_and_an_unset_message_stays_unset", func(t *testing.T) {
		s, _ := newStore(t)
		save(t, s, BotHold{Project: cursorAlpha, PR: 9, Method: botMerge}, first, BotHold{Project: botProject, PR: 1, Method: botRebase})
		first := first
		first.HeldAt = t0
		want := []BotHold{first, {Project: cursorAlpha, PR: 9, Method: botMerge, HeldAt: t0}}
		if diff := cmp.Diff(want, read(t, s, cursorAlpha)); diff != "" {
			t.Errorf("BotHolds (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-38_a_newer_setting_replaces_the_old_one_and_a_drop_removes_only_its_PR", func(t *testing.T) {
		s, _ := newStore(t)
		save(t, s, first, BotHold{Project: cursorAlpha, PR: 9, Method: botMerge}, BotHold{Project: cursorAlpha, PR: 7, Method: botRebase})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.DropBotHold(ctx, cursorAlpha, 9) })
		want := []BotHold{{Project: cursorAlpha, PR: 7, Method: botRebase, HeldAt: t0}}
		if diff := cmp.Diff(want, read(t, s, cursorAlpha)); diff != "" {
			t.Errorf("BotHolds (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-38_an_incomplete_setting_is_invalid", func(t *testing.T) {
		s, _ := newStore(t)
		for _, h := range []BotHold{{PR: 7, Method: botSquash}, {Project: cursorAlpha, Method: botSquash}, {Project: cursorAlpha, PR: 7}} {
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SaveBotHold(ctx, h) })
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("SaveBotHold(%+v) = %v, want ErrInvalid", h, err)
			}
		}
	})
	t.Run("MG-38_a_failing_table_is_an_error_never_an_empty_answer", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.db.Exec(`DROP TABLE bot_holds`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.BotHolds(ctx, cursorAlpha); err == nil {
			t.Error("BotHolds = nil error, want the read error")
		}
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SaveBotHold(ctx, first) }); err == nil {
			t.Error("SaveBotHold = nil, want the write error")
		}
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.DropBotHold(ctx, cursorAlpha, 7) }); err == nil {
			t.Error("DropBotHold = nil, want the write error")
		}
	})
}
