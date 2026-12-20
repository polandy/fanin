package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const hintPrompt = "implement the parser"

const (
	ownHintA = "pick this one"
	ownHintB = "own hint"
)

func promptTask(id, prompt string) model.Task {
	t := task(id)
	t.Prompt = prompt
	return t
}

func rawHint(t *testing.T, s *Store, id model.RunID) string {
	t.Helper()
	var h string
	if err := s.db.QueryRowContext(context.Background(), `SELECT hint FROM runs WHERE id = ?`, string(id)).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

func startHintRun(t *testing.T, s *Store, task model.TaskID, n int, hint string) model.RunID {
	t.Helper()
	id := model.RunID(fmt.Sprintf("%s-r%d", task, n))
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: id, TaskID: task, Number: n, Hint: hint, State: model.RunSucceeded})
	})
	return id
}

// TestRunHintStorage: SQ-40, a run stores its hint only when it differs from the task's prompt.
func TestRunHintStorage(t *testing.T) {
	ctx := context.Background()
	newTask := func(t *testing.T) *Store {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, promptTask("t1", hintPrompt)) })
		return s
	}
	t.Run("SQ-40_a_hint_equal_to_the_prompt_is_not_stored_and_reads_the_prompt", func(t *testing.T) {
		s := newTask(t)
		id := startHintRun(t, s, "t1", 1, hintPrompt)
		if got := rawHint(t, s, id); got != "" {
			t.Errorf("stored hint %q, want none", got)
		}
		if r, err := s.Run(ctx, id); err != nil || r.Hint != hintPrompt {
			t.Errorf("Run hint = %q, %v; want the prompt", r.Hint, err)
		}
	})
	t.Run("SQ-40_an_empty_hint_stays_empty_and_survives_a_prompt_edit", func(t *testing.T) {
		s := newTask(t)
		id := startHintRun(t, s, "t1", 1, "")
		check := func(when string) {
			t.Helper()
			if r, err := s.Run(ctx, id); err != nil || r.Hint != "" {
				t.Errorf("%s: Run hint = %q, %v; want none", when, r.Hint, err)
			}
		}
		check("created")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			cur, err := tx.Task(ctx, "t1")
			if err != nil {
				return err
			}
			next := cur.Text()
			next.Prompt = "a new prompt"
			_, err = tx.EditTask(ctx, "t1", cur.Revision, next)
			return err
		})
		check("after a prompt edit")
	})
	t.Run("SQ-40_a_differing_hint_is_stored_and_read", func(t *testing.T) {
		s := newTask(t)
		id := startHintRun(t, s, "t1", 1, ownHintA)
		if got := rawHint(t, s, id); got != ownHintA {
			t.Errorf("stored hint %q, want the hint", got)
		}
		if r, err := s.Run(ctx, id); err != nil || r.Hint != ownHintA {
			t.Errorf("Run hint = %q, %v", r.Hint, err)
		}
	})
	t.Run("SQ-40_a_follow_up_run_reads_the_hint_of_its_predecessor", func(t *testing.T) {
		for _, hint := range []string{hintPrompt, ownHintA} {
			s := newTask(t)
			first := startHintRun(t, s, "t1", 1, hint)
			prev, err := s.Run(ctx, first)
			if err != nil {
				t.Fatal(err)
			}
			next := startHintRun(t, s, "t1", 2, prev.Hint)
			got, err := s.Run(ctx, next)
			if err != nil || got.Hint != prev.Hint || got.Hint != hint {
				t.Errorf("follow-up hint = %q, %v; want %q", got.Hint, err, hint)
			}
			if rawHint(t, s, next) != rawHint(t, s, first) {
				t.Errorf("stored hints differ: %q and %q", rawHint(t, s, next), rawHint(t, s, first))
			}
		}
	})
	t.Run("SQ-40_a_capped_prompt_is_not_stored_twice", func(t *testing.T) {
		s, _ := newStore(t)
		long := fmt.Sprintf("%*s", model.RunHintCap+10, "x")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, promptTask("t1", long)) })
		id := startHintRun(t, s, "t1", 1, model.CapHint(long))
		if got := rawHint(t, s, id); got != "" {
			t.Errorf("stored %d bytes, want none", len(got))
		}
	})
	t.Run("SQ-40_a_prompt_edit_keeps_the_old_prompt_for_the_runs_that_read_it", func(t *testing.T) {
		s := newTask(t)
		id := startHintRun(t, s, "t1", 1, hintPrompt)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			cur, err := tx.Task(ctx, "t1")
			if err != nil {
				return err
			}
			next := cur.Text()
			next.Prompt = "a new prompt"
			_, err = tx.EditTask(ctx, "t1", cur.Revision, next)
			return err
		})
		if r, err := s.Run(ctx, id); err != nil || r.Hint != hintPrompt {
			t.Errorf("Run hint = %q, %v; want the prompt at run start", r.Hint, err)
		}
	})
	t.Run("SQ-40_a_run_without_its_task_is_corrupt_not_empty", func(t *testing.T) {
		s := newTask(t)
		id := startHintRun(t, s, "t1", 1, hintPrompt)
		conn, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{`PRAGMA foreign_keys = OFF`, `DELETE FROM tasks WHERE id = 't1'`} {
			if _, err := conn.ExecContext(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		if r, err := s.Run(ctx, id); !errors.Is(err, ErrCorrupt) {
			t.Errorf("Run = %+v, %v; want ErrCorrupt", r, err)
		}
	})
}

// TestDedupRunHintsMigration: SQ-40, the upgrade empties hints equal to the prompt in batches and keeps the others.
func TestDedupRunHintsMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	clk := clock.NewManual(t0)
	old, err := open(ctx, path, clk, migrationsBefore(t, "0086"))
	if err != nil {
		t.Fatal(err)
	}
	leanEventsOn(t, old)
	mustTx(t, old, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, promptTask("t1", hintPrompt)) })
	leanEventsOff(t, old)
	total := hintDedupBatch*2 + 5
	for i := 1; i <= total; i++ {
		hint := hintPrompt
		switch {
		case i%10 == 0:
			hint = ownHintB
		case i%7 == 0:
			hint = ""
		}
		if _, err := old.db.ExecContext(ctx, `INSERT INTO runs (id, task_id, number, slot, branch, token, fix_rounds,
			review_nudges, stalls, input_tokens, output_tokens, total_tokens, state, result, started_at, ended_at, host,
			agent, workspace, tab, pane, context_pct, footer_waits, continue_nudges, secure_nudges, hint, tail,
			seen_input, seen_output, runtime, billable_tokens, compactions, compacting)
			VALUES (?, 't1', ?, 0, '', '', 0, 0, 0, 0, 0, 0, 'succeeded', '', ?, 0, '', '', '', '', '', 0, 0, 0, 0, ?, '',
			0, 0, '', 0, 0, 0)`, fmt.Sprintf("r%04d", i), i, toDB(t0), hint); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, clk)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closeOnCleanup(t, s)
	for _, i := range []int{1, 7, 14, hintDedupBatch, hintDedupBatch + 1, total - 5, total} {
		id := model.RunID(fmt.Sprintf("r%04d", i))
		want, wantRaw := hintPrompt, ""
		switch {
		case i%10 == 0:
			want, wantRaw = ownHintB, ownHintB
		case i%7 == 0:
			want, wantRaw = "", ""
		}
		if got := rawHint(t, s, id); got != wantRaw {
			t.Errorf("run %d stored hint %q, want %q", i, got, wantRaw)
		}
		if r, err := s.Run(ctx, id); err != nil || r.Hint != want {
			t.Errorf("run %d reads hint %q, %v; want %q", i, r.Hint, err, want)
		}
	}
}
