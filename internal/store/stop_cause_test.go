package store

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const stopCauseMigration = "0114_question_cause.sql"

func causeQuestion(cause model.StopCause) model.OwnerQuestion {
	return model.OwnerQuestion{ID: "q1", TaskID: "t1", Kind: model.QuestionStuck, Question: "proj: stuck",
		Cause: cause, Options: []model.Option{{Label: "a"}, {Label: "b"}}}
}

// TestQuestionCause covers SCENARIOS AU-1 in the store.
func TestQuestionCause(t *testing.T) {
	ctx := context.Background()

	t.Run("AU-1_a_question_without_a_cause_is_refused_and_a_stored_one_reads_back", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AskQuestion(ctx, causeQuestion(""))
			return err
		})
		if !errors.Is(err, model.ErrInvalidQuestion) {
			t.Fatalf("AskQuestion without a cause = %v, want ErrInvalidQuestion", err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AskQuestion(ctx, causeQuestion(model.StopWorker))
			return err
		})
		q, err := s.Question(ctx, "q1")
		if err != nil || q.Cause != model.StopWorker {
			t.Fatalf("Question = cause %q, %v; want %q", q.Cause, err, model.StopWorker)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE owner_questions SET cause = 'nap'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Question(ctx, "q1"); !errors.Is(err, model.ErrUnknownValue) {
			t.Errorf("Question with an unknown stored cause = %v, want ErrUnknownValue", err)
		}
	})

	t.Run("AU-1_the_migration_keeps_retryable_as_transient", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		before := fstest.MapFS{}
		entries, err := fs.ReadDir(migrationFS, migrationDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() >= stopCauseMigration {
				continue
			}
			data, err := fs.ReadFile(migrationFS, migrationDir+"/"+e.Name())
			if err != nil {
				t.Fatal(err)
			}
			before[migrationDir+"/"+e.Name()] = &fstest.MapFile{Data: data}
		}
		old, err := open(ctx, path, clock.NewManual(t0), before)
		if err != nil {
			t.Fatalf("open before the migration: %v", err)
		}
		insertPreRankTask(t, old, "t1", "p", "", false, t0)
		for id, retryable := range map[string]int{"q1": 1, "q2": 0} {
			if _, err := old.db.ExecContext(ctx, `INSERT INTO owner_questions (id, task_id, run_id, project, kind,
				allow_text, question, options, recommended, answer, asked_at, answered_at, task_revision, answered_by,
				widen_paths, retryable, head) VALUES (?, 't1', '', 'p', 'stuck', 0, 'x', '[]', 0, '', 0, 0, 1, '', '[]', ?, '')`,
				id, retryable); err != nil {
				t.Fatal(err)
			}
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
		if err != nil {
			t.Fatalf("open with the migration: %v", err)
		}
		closeOnCleanup(t, s)
		for id, want := range map[string]model.StopCause{"q1": model.StopTransient, "q2": model.StopOther} {
			q, err := s.Question(ctx, id)
			if err != nil || q.Cause != want {
				t.Errorf("question %s cause = %q (%v), want %q", id, q.Cause, err, want)
			}
		}
	})
}
