package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// screen is n numbered lines, the way a pane tail reads.
func screen(n int) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %03d", i+1)
	}
	return strings.Join(lines, "\n")
}

func tailOf(t *testing.T, s *Store, id model.RunID) string {
	t.Helper()
	r, err := s.Run(context.Background(), id)
	if err != nil {
		t.Fatalf("Run(%s): %v", id, err)
	}
	return r.Tail
}

func startRun(t *testing.T, s *Store, task model.TaskID, tail string) model.RunID {
	t.Helper()
	id := model.RunID(string(task) + "-r1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: id, TaskID: task, Number: 1, Slot: 1, State: model.RunWorking}); err != nil {
			return err
		}
		return tx.SetRunTail(ctx, id, tail)
	})
	return id
}

// TestRunTailRetention: SQ-34, the pane tail is kept whole only while the run lives.
func TestRunTailRetention(t *testing.T) {
	ctx := context.Background()
	t.Run("SQ-34_a_live_run_keeps_the_full_tail", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		id := startRun(t, s, "t1", screen(200))
		if got := tailOf(t, s, id); got != screen(200) {
			t.Errorf("live tail has %d bytes, want the full %d", len(got), len(screen(200)))
		}
	})
	t.Run("SQ-34_an_ended_run_keeps_the_last_lines", func(t *testing.T) {
		for _, to := range []model.RunState{model.RunTimedOut, model.RunFailed, model.RunRolledOver, model.RunCanceled} {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			id := startRun(t, s, "t1", screen(200))
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunState(ctx, id, to, "") })
			want := model.LastLines(screen(200), model.RunTailLines)
			if got := tailOf(t, s, id); got != want || !strings.HasSuffix(got, "line 200") ||
				strings.Count(got, "\n")+1 != model.RunTailLines {
				t.Errorf("%s: tail = %q, want the last %d lines", to, got, model.RunTailLines)
			}
		}
	})
	t.Run("SQ-34_a_late_tail_of_an_ended_run_is_trimmed", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		id := startRun(t, s, "t1", "x")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunState(ctx, id, model.RunCanceled, "") })
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunTail(ctx, id, screen(200)) })
		if got := tailOf(t, s, id); strings.Count(got, "\n")+1 != model.RunTailLines {
			t.Errorf("late tail has %d lines, want %d", strings.Count(got, "\n")+1, model.RunTailLines)
		}
	})
	t.Run("SQ-34_the_run_read_in_the_ending_transaction_still_has_the_full_tail", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		id := startRun(t, s, "t1", screen(200))
		before, err := s.Run(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunState(ctx, id, model.RunRolledOver, "") })
		if got := model.LastLines(before.Tail, model.RunTailLines); got != tailOf(t, s, id) {
			t.Errorf("handover lines %q differ from the kept tail", got)
		}
	})
	t.Run("SQ-34_a_failing_trim_rolls_back_the_state_change", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		id := startRun(t, s, "t1", screen(200))
		if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER no_trim BEFORE UPDATE OF tail ON runs
			BEGIN SELECT RAISE(ABORT, 'no trim'); END`); err != nil {
			t.Fatal(err)
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetRunState(ctx, id, model.RunFailed, "")
		})
		if err == nil || !strings.Contains(err.Error(), "no trim") {
			t.Fatalf("SetRunState with a failing trim = %v, want the trim error", err)
		}
		r, err := s.Run(ctx, id)
		if err != nil || r.State != model.RunWorking || r.Tail != screen(200) {
			t.Errorf("run after the failure = %v, %d bytes of tail, %v; want working with the full tail", r.State, len(r.Tail), err)
		}
	})
	t.Run("SQ-34_a_hint_is_capped_on_write", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "t1-r1", TaskID: "t1", Number: 1, Slot: 1, State: model.RunWorking,
				Hint: strings.Repeat("é", model.RunHintCap)})
		})
		r, err := s.Run(ctx, "t1-r1")
		if err != nil || len(r.Hint) > model.RunHintCap || len(r.Hint) < model.RunHintCap-1 {
			t.Errorf("hint has %d bytes, %v; want at most %d", len(r.Hint), err, model.RunHintCap)
		}
	})
}

// TestTrimEndedTailsMigration: SQ-34, the upgrade trims old ended runs in batches and leaves the rest.
func TestTrimEndedTailsMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	clk := clock.NewManual(t0)
	old, err := open(ctx, path, clk, migrationsBefore(t, "0064"))
	if err != nil {
		t.Fatal(err)
	}
	total := tailTrimBatch*2 + 5
	// raw rows: the old schema has no state_since, which CreateRun reads
	mustTx(t, old, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
	for i := 1; i <= total+2; i++ {
		if _, err := old.db.ExecContext(ctx, `INSERT INTO runs (id, task_id, number, slot, branch, token, fix_rounds,
			review_nudges, stalls, input_tokens, output_tokens, total_tokens, state, result, started_at, ended_at, host,
			agent, workspace, tab, pane, context_pct, footer_waits, continue_nudges, secure_nudges, hint, tail,
			seen_input, seen_output, runtime, billable_tokens, compactions, compacting)
			VALUES (?, 't1', ?, ?, '', '', 0, 0, 0, 0, 0, 0, 'working', '', ?, 0, '', '', '', '', '', 0, 0, 0, 0, '', '',
			0, 0, '', 0, 0, 0)`, fmt.Sprintf("r%04d", i), i, i, toDB(t0)); err != nil {
			t.Fatal(err)
		}
	}
	full := screen(300)
	ended, recent := toDB(t0.Add(-48*tailTrimAge)), toDB(t0)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := old.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE runs SET tail = ?`, full)
	exec(`UPDATE runs SET state = 'succeeded', ended_at = ? WHERE number <= ?`, ended, total)
	exec(`UPDATE runs SET state = 'succeeded', ended_at = ? WHERE number = ?`, recent, total+1)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, clk)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closeOnCleanup(t, s)
	want := model.LastLines(full, model.RunTailLines)
	for _, i := range []int{1, tailTrimBatch, tailTrimBatch + 1, total} {
		if got := tailOf(t, s, model.RunID(fmt.Sprintf("r%04d", i))); got != want {
			t.Errorf("run %d of the batches: tail has %d bytes, want the trimmed %d", i, len(got), len(want))
		}
	}
	for _, i := range []int{total + 1, total + 2} {
		if got := tailOf(t, s, model.RunID(fmt.Sprintf("r%04d", i))); got != full {
			t.Errorf("run %d (recent or live): tail has %d bytes, want the full %d", i, len(got), len(full))
		}
	}
}
