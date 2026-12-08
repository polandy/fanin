package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// editedText is the task text the edits write.
const editedText = "new text"

func editTx(t *testing.T, s *Store, ctx context.Context, id model.TaskID, rev int64, next model.TaskText) ([]string,
	error) {
	t.Helper()
	var fields []string
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		var err error
		fields, err = tx.EditTask(ctx, id, rev, next)
		return err
	})
	return fields, err
}

// see SCENARIOS IN-7
func testIN7EditTaskKeepsTheValuesBefore(t *testing.T) {
	ctx := model.WithActor(context.Background(), model.ActorOwner)
	s, _ := newStore(t)
	createTasks(t, s, "t1", "t2")
	cur, err := s.Task(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	next := cur.Text()
	next.Prompt, next.Priority, next.After = editedText, model.PriorityHigh, []model.TaskID{"t2"}
	fields, err := editTx(t, s, ctx, "t1", cur.Revision, next)
	if err != nil {
		t.Fatalf("EditTask: %v", err)
	}
	want := []string{model.EditFieldText, model.EditFieldPriority, model.EditFieldAfter}
	if d := cmp.Diff(want, fields); d != "" {
		t.Errorf("fields (-want +got):\n%s", d)
	}
	got, err := s.Task(ctx, "t1")
	if err != nil || got.Prompt != editedText || got.Revision != cur.Revision+1 || !cmp.Equal(got.After, next.After) {
		t.Errorf("task = %+v, %v; want the new text at the next revision", got, err)
	}
	edits, err := s.TaskEdits(ctx, "t1")
	if err != nil {
		t.Fatalf("TaskEdits: %v", err)
	}
	wantEdits := []model.TaskEdit{{Seq: 1, TaskID: "t1", At: t0, Actor: model.ActorOwner, Fields: want,
		Before: model.TaskText{Title: cur.Title, Priority: model.PriorityNormal, After: []model.TaskID{}}}}
	if d := cmp.Diff(wantEdits, edits); d != "" {
		t.Errorf("edits (-want +got):\n%s", d)
	}
	if types := eventTypes(t, s, "t1"); types[len(types)-1] != model.EventTaskEdited {
		t.Errorf("events = %v; want task_edited last", types)
	}
	if fields, err := editTx(t, s, ctx, "t1", got.Revision, got.Text()); err != nil || fields != nil {
		t.Errorf("unchanged edit = %v, %v; want no fields and no error", fields, err)
	}
	if edits, _ := s.TaskEdits(ctx, "t1"); len(edits) != 1 {
		t.Errorf("edits after a no-op = %d; want 1", len(edits))
	}
}

// see SCENARIOS IN-7, IN-12
func testIN12EditTaskRefusals(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	cur, err := s.Task(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	bad := cur.Text()
	bad.Priority = unknownValue
	var stale *StaleRevisionError
	for _, tc := range []struct {
		name string
		id   model.TaskID
		rev  int64
		next model.TaskText
		is   func(error) bool
	}{
		{"stale_revision", "t1", cur.Revision + 1, cur.Text(), func(err error) bool { return errors.As(err, &stale) }},
		{"unknown_priority", "t1", cur.Revision, bad, func(err error) bool { return errors.Is(err, ErrInvalid) }},
		{"unknown_task", "t9", cur.Revision, cur.Text(), func(err error) bool { return errors.Is(err, ErrNotFound) }},
	} {
		t.Run("IN-12_"+tc.name, func(t *testing.T) {
			if _, err := editTx(t, s, ctx, tc.id, tc.rev, tc.next); !tc.is(err) {
				t.Errorf("EditTask = %v; want the %s refusal", err, tc.name)
			}
		})
	}
	if edits, err := s.TaskEdits(ctx, "t1"); err != nil || len(edits) != 0 {
		t.Errorf("edits = %v, %v; want none", edits, err)
	}
}

// see SCENARIOS IN-8, IN-11
func testIN8StartedAndQueuedBy(t *testing.T) {
	ctx := model.WithActor(context.Background(), model.ActorQueue)
	s, _ := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
	createTasks(t, s, "t2")
	if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		return tx.CreateTask(ctx, task("t3"))
	}); err != nil {
		t.Fatal(err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: "t1-run-1", TaskID: "t1", Number: 1})
	})
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for id, want := range map[model.TaskID]bool{"t1": true, "t2": false} {
			if got, err := tx.Started(ctx, id); err != nil || got != want {
				t.Errorf("Started(%s) = %v, %v; want %v", id, got, err, want)
			}
		}
		if by, err := tx.QueuedBy(ctx, "t3"); err != nil || by != model.ActorQueue {
			t.Errorf("QueuedBy(t3) = %q, %v; want the queue actor", by, err)
		}
		if _, err := tx.QueuedBy(ctx, "t9"); !errors.Is(err, ErrNotFound) {
			t.Errorf("QueuedBy(t9) = %v; want ErrNotFound", err)
		}
		return nil
	})
}

// see SCENARIOS IN-7: an unreadable history row is an error, never an empty history.
func testIN7CorruptEditIsError(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	cur, err := s.Task(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	next := cur.Text()
	next.Prompt = editedText
	if _, err := editTx(t, s, ctx, "t1", cur.Revision, next); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE task_edits SET after_ids = 'not json'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TaskEdits(ctx, "t1"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("TaskEdits = %v; want ErrCorrupt", err)
	}
}

func TestTaskEdit(t *testing.T) {
	t.Run("IN-7_edit_task_keeps_the_values_before", testIN7EditTaskKeepsTheValuesBefore)
	t.Run("IN-12_edit_task_refusals_write_nothing", testIN12EditTaskRefusals)
	t.Run("IN-8_started_and_queued_by", testIN8StartedAndQueuedBy)
	t.Run("IN-7_a_corrupt_edit_is_an_error", testIN7CorruptEditIsError)
}
