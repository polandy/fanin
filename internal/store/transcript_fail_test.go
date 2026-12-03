package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func TestTranscriptFailures(t *testing.T) {
	ctx := context.Background()
	group := model.TranscriptGroup{Model: usageModelB, Calls: 1, TokenCount: model.TokenCount{Input: 1}}

	t.Run("OB-8_an_unread_transcript_books_once_per_phase", func(t *testing.T) {
		s := usageRig(t)
		for range 2 {
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.AddUnreadTranscript(ctx, "r1") })
		}
		if got := totals(t, s); len(got) != 1 || got[0].Missing != 1 {
			t.Errorf("totals = %+v, want one missing reading", got)
		}
	})

	t.Run("OB-8_an_invalid_transcript_is_ErrInvalid", func(t *testing.T) {
		s := usageRig(t)
		bad := transcript(model.TranscriptGroup{Model: usageModelB, TokenCount: model.TokenCount{Input: -1}})
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { _, err := tx.AddTranscript(ctx, "r1", bad); return err })
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("AddTranscript(negative) = %v, want ErrInvalid", err)
		}
	})

	cases := []struct {
		name string
		drop string
		fn   func(ctx context.Context, tx *Tx) error
	}{
		{"OB-8_unread_transcript_of_an_unknown_run", "", func(ctx context.Context, tx *Tx) error {
			return tx.AddUnreadTranscript(ctx, usageUnknown)
		}},
		{"OB-8_unread_last_reading", "run_transcript", func(ctx context.Context, tx *Tx) error {
			_, err := tx.AddTranscript(ctx, "r1", transcript(group))
			return err
		}},
		{"OB-8_unwritable_ledger", "token_usage", func(ctx context.Context, tx *Tx) error {
			_, err := tx.AddTranscript(ctx, "r1", transcript(group))
			return err
		}},
		{"OB-8_unwritable_ledger_for_an_unread_transcript", "token_usage", func(ctx context.Context, tx *Tx) error {
			return tx.AddUnreadTranscript(ctx, "r1")
		}},
		{"OB-10_unwritable_first_review", "task_quality", func(ctx context.Context, tx *Tx) error {
			return tx.NoteFirstReview(ctx, usageTask, model.ReviewReady)
		}},
		{"OB-10_unknown_task_of_a_first_review", "", func(ctx context.Context, tx *Tx) error {
			return tx.NoteFirstReview(ctx, usageUnknown, model.ReviewReady)
		}},
		{"OB-10_unwritable_red_ci", "task_quality", func(ctx context.Context, tx *Tx) error {
			return tx.CountRedCI(ctx, usageTask)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := usageRig(t)
			if tc.drop != "" {
				if _, err := s.db.ExecContext(ctx, `DROP TABLE `+tc.drop); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Transition(ctx, tc.fn); err == nil {
				t.Error("got nil, want an error")
			}
		})
	}

	t.Run("OB-9_an_unreadable_quality_record_fails_the_per_task_ledger", func(t *testing.T) {
		s := usageRig(t)
		if _, err := s.db.ExecContext(ctx, `DROP TABLE task_quality`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.TaskTokens(ctx, 1); err == nil {
			t.Error("TaskTokens = nil, want an error")
		}
	})
}
