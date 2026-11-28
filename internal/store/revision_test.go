package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

func readRevision(t *testing.T, s *Store, id model.TaskID) int64 {
	t.Helper()
	task, err := s.Task(context.Background(), id)
	if err != nil {
		t.Fatalf("Task(%s): %v", id, err)
	}
	return task.Revision
}

// Every write bumps the revision (see SCENARIOS OA-10).
func TestOA10TaskRevisionCountsEveryWrite(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	if got := readRevision(t, s, "t1"); got != model.FirstRevision {
		t.Fatalf("revision of a new task = %d, want %d", got, model.FirstRevision)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskState(ctx, "t1", model.TaskRunning, "")
	})
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskStateAt(ctx, "t1", model.FirstRevision+1, model.TaskGating, "")
	})
	if got := readRevision(t, s, "t1"); got != model.FirstRevision+2 {
		t.Errorf("revision after two writes = %d, want %d", got, model.FirstRevision+2)
	}
}

func TestOA10StaleRevisionWritesNothing(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskStateAt(ctx, "t1", model.FirstRevision+5, model.TaskRunning, "")
	})
	var stale *StaleRevisionError
	if !errors.Is(err, ErrStaleRevision) || !errors.As(err, &stale) {
		t.Fatalf("stale write = %v, want ErrStaleRevision", err)
	}
	want := StaleRevisionError{Task: "t1", Expected: model.FirstRevision + 5, Actual: model.FirstRevision}
	if d := cmp.Diff(want, *stale); d != "" {
		t.Errorf("stale error (-want +got):\n%s", d)
	}
	if msg := err.Error(); !strings.Contains(msg, "revision 1, the write expected 6; read the task again") {
		t.Errorf("stale message = %q, want both revisions and the fix", msg)
	}
	got, err := s.Task(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != model.TaskQueued || got.Revision != model.FirstRevision {
		t.Errorf("task after the stale write = %s rev %d, want queued rev %d", got.State, got.Revision,
			model.FirstRevision)
	}
	if d := cmp.Diff([]model.EventType{model.EventTaskCreated}, eventTypes(t, s, "t1")); d != "" {
		t.Errorf("events (-want +got):\n%s", d)
	}
}

// Two stores on one file are two writers; only the first write at the read revision lands (see SCENARIOS OA-10).
func TestOA10ConcurrentWritersLoseOnStaleRevision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fanin.db")
	clk := clock.NewManual(t0)
	a, b := openStore(t, path, clk), openStore(t, path, clk)
	createTasks(t, a, "t1")
	seenA, seenB := readRevision(t, a, "t1"), readRevision(t, b, "t1")
	mustTx(t, a, func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskStateAt(ctx, "t1", seenA, model.TaskRunning, "writer a")
	})
	err := b.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskStateAt(ctx, "t1", seenB, model.TaskCanceled, "writer b")
	})
	if !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("second writer = %v, want ErrStaleRevision", err)
	}
	got, err := b.Task(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != model.TaskRunning || got.Revision != seenA+1 {
		t.Errorf("task = %s rev %d, want running rev %d (writer a's)", got.State, got.Revision, seenA+1)
	}
}

func TestOA9QuestionKeepsTheRevisionItWasAskedAt(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskState(ctx, "t1", model.TaskRunning, "")
	})
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		id, err = tx.AskQuestion(ctx, question("t1"))
		return err
	})
	q, err := s.Question(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if q.TaskRevision != model.FirstRevision+1 {
		t.Errorf("question revision = %d, want %d", q.TaskRevision, model.FirstRevision+1)
	}
}

// Questions asked at the same instant are ordered as they were asked, never by their random IDs.
func TestOA9NewestOpenQuestionIsTheLastAsked(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	var last string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, id := range []string{"z-first", "m-second", "a-third"} {
			q := question("t1")
			q.ID = id
			if _, err := tx.AskQuestion(ctx, q); err != nil {
				return err
			}
			last = id
		}
		return nil
	})
	got, err := s.OpenTaskQuestion(context.Background(), "t1")
	if err != nil || got.ID != last {
		t.Errorf("OpenTaskQuestion = %q %v, want %q", got.ID, err, last)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if got, err := tx.OpenTaskQuestion(ctx, "t1"); err != nil || got.ID != last {
			t.Errorf("Tx.OpenTaskQuestion = %q %v, want %q", got.ID, err, last)
		}
		if _, err := tx.OpenTaskQuestion(ctx, "t2"); !errors.Is(err, ErrNotFound) {
			t.Errorf("Tx.OpenTaskQuestion(t2) = %v, want ErrNotFound", err)
		}
		return nil
	})
	open, err := s.OpenQuestions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, q := range open {
		ids = append(ids, q.ID)
	}
	if d := cmp.Diff([]string{"z-first", "m-second", "a-third"}, ids); d != "" {
		t.Errorf("open questions (-want +got):\n%s", d)
	}
}

func TestOA10StaleRevisionOfAnUnknownTaskIsNotFound(t *testing.T) {
	s, _ := newStore(t)
	err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskStateAt(ctx, "nope", model.FirstRevision, model.TaskRunning, "")
	})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("SetTaskStateAt(unknown) = %v, want ErrNotFound", err)
	}
}
