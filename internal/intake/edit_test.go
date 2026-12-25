package intake

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	editText    = "add the edit command to the CLI with tests for the queued and the started task"
	editNewText = "add the edit command to the CLI and the API with tests for every refusal path\nsecond line"
)

func ptr[T any](v T) *T { return &v }

func enqueueEditable(t *testing.T, svc *Service, ctx context.Context, after ...model.TaskID) model.Task {
	t.Helper()
	task, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: editText, After: after})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	return task
}

func startRun(t *testing.T, st *store.Store, id model.TaskID) {
	t.Helper()
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: model.RunID(id + "-run-1"), TaskID: id, Number: 1})
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
}

// see SCENARIOS IN-7
func testIN7EditKeepsIDAndHistory(t *testing.T) {
	svc, st := newService(t)
	ctx := model.WithActor(context.Background(), model.ActorOwner)
	dep := enqueueEditable(t, svc, ctx)
	task := enqueueEditable(t, svc, ctx)
	got, err := svc.Edit(ctx, task.ID, EditRequest{Task: ptr(editNewText), Model: ptr(modelOpus),
		Priority: ptr(model.PriorityHigh), After: ptr([]model.TaskID{dep.ID, dep.ID})})
	if err != nil {
		t.Fatalf("Edit: %v", err)
	}
	want := []string{model.EditFieldText, model.EditFieldTitle, model.EditFieldModel, model.EditFieldPriority,
		model.EditFieldAfter}
	if diff := cmp.Diff(want, got.Fields); diff != "" {
		t.Errorf("fields (-want +got):\n%s", diff)
	}
	w := got.Task
	if w.ID != task.ID || w.Prompt != editNewText || w.Title != "add the edit command to the CLI and the API with tests "+
		"for every refusal path" || w.OwnerModel != modelOpus || w.Priority != model.PriorityHigh ||
		!cmp.Equal(w.After, []model.TaskID{dep.ID}) || w.State != model.TaskQueued || w.Rank != task.Rank {
		t.Errorf("task = %+v; want the new fields under the same id, state and rank", w)
	}
	edits, err := st.TaskEdits(ctx, task.ID)
	if err != nil {
		t.Fatalf("TaskEdits: %v", err)
	}
	if len(edits) != 1 || edits[0].Actor != model.ActorOwner || edits[0].Before.Prompt != editText ||
		edits[0].Before.Priority != model.PriorityNormal || !cmp.Equal(edits[0].Fields, want) {
		t.Errorf("edits = %+v; want one by the owner that keeps the old text", edits)
	}
	ev, err := st.LastTaskEvent(ctx, task.ID, model.EventTaskEdited)
	if err != nil {
		t.Fatalf("LastTaskEvent: %v", err)
	}
	if ev.Actor != model.ActorOwner || ev.Detail != model.EditDetail+strings.Join(want, ", ") {
		t.Errorf("event = %+v; want task_edited by the owner naming the fields", ev)
	}
	again, err := svc.Edit(ctx, task.ID, EditRequest{Title: ptr("  own title  ")})
	if err != nil || again.Task.Title != "own title" || !cmp.Equal(again.Fields, []string{model.EditFieldTitle}) {
		t.Errorf("title edit = %+v, %v; want only the trimmed title changed", again, err)
	}
	same, err := svc.Edit(ctx, task.ID, EditRequest{Task: ptr(editNewText + " and more")})
	if err != nil || same.Task.Title != "own title" {
		t.Errorf("text edit after a title edit = %+v, %v; want the own title kept", same, err)
	}
}

// see SCENARIOS IN-8
func testIN8StartedTaskIsNotEditable(t *testing.T) {
	svc, st := newService(t)
	ctx := context.Background()
	task := enqueueEditable(t, svc, ctx)
	startRun(t, st, task.ID)
	_, err := svc.Edit(ctx, task.ID, EditRequest{Task: ptr(editNewText)})
	if !errors.Is(err, ErrNotEditable) || !strings.Contains(err.Error(), "--replacement") {
		t.Fatalf("Edit of a started task = %v; want ErrNotEditable naming the replacement path", err)
	}
	if got, _ := st.Task(ctx, task.ID); got.Prompt != editText {
		t.Errorf("prompt = %q; want the old text", got.Prompt)
	}
	done := enqueueEditable(t, svc, ctx)
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, done.ID, model.TaskCanceled, "test")
	}); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := svc.Edit(ctx, done.ID, EditRequest{Task: ptr(editNewText)}); !errors.Is(err, ErrNotEditable) {
		t.Errorf("Edit of a canceled task = %v; want ErrNotEditable", err)
	}
	if _, err := svc.Edit(ctx, "alpha-404", EditRequest{Task: ptr(editNewText)}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Edit of an unknown task = %v; want ErrNotFound", err)
	}
}

// see SCENARIOS IN-10
func testIN10IntakeChecksRunAgain(t *testing.T) {
	svc, st := newService(t)
	ctx := context.Background()
	a := enqueueEditable(t, svc, ctx)
	b := enqueueEditable(t, svc, ctx, a.ID)
	other, err := svc.Enqueue(ctx, TaskRequest{Project: projGitea, Task: editText})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	for _, tc := range []struct {
		name string
		req  EditRequest
		want string
	}{
		{"cycle", EditRequest{After: ptr([]model.TaskID{b.ID})}, string(a.ID) + " -> " + string(b.ID)},
		{"self", EditRequest{After: ptr([]model.TaskID{a.ID})}, "the task itself"},
		{"unknown_after", EditRequest{After: ptr([]model.TaskID{"alpha-99"})}, "is no task"},
		{"other_project", EditRequest{After: ptr([]model.TaskID{other.ID})}, "belongs to project"},
		{"unknown_model", EditRequest{Model: ptr("gpt")}, "is not a model"},
		{"unknown_priority", EditRequest{Priority: ptr(model.Priority("urgent"))}, "priority"},
		{"empty_text", EditRequest{Task: ptr("  ")}, "empty task text"},
		{"empty_title", EditRequest{Title: ptr("")}, "empty title"},
	} {
		t.Run("IN-10_"+tc.name, func(t *testing.T) {
			_, err := svc.Edit(ctx, a.ID, tc.req)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Edit = %v; want ErrInvalid naming %q", err, tc.want)
			}
		})
	}
	if got, _ := st.Task(ctx, a.ID); got.Prompt != editText || len(got.After) != 0 {
		t.Errorf("task = %+v; want it unchanged", got)
	}
	got, err := svc.Edit(ctx, a.ID, EditRequest{Task: ptr("fix it")})
	if err != nil || len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "2 words") {
		t.Errorf("thin edit = %+v, %v; want it saved with one thin-text warning", got, err)
	}
}

// see SCENARIOS IN-11
func testIN11QueueTokenEditsOnlyItsOwn(t *testing.T) {
	svc, st := newService(t)
	owner := model.WithActor(context.Background(), model.ActorOwner)
	queue := model.WithActor(context.Background(), model.ActorQueue)
	theirs := enqueueEditable(t, svc, owner)
	mine := enqueueEditable(t, svc, queue)
	if _, err := svc.Edit(queue, theirs.ID, EditRequest{Task: ptr(editNewText)}); !errors.Is(err, ErrNotYours) {
		t.Errorf("queue edit of the owner's task = %v; want ErrNotYours", err)
	}
	if got, _ := st.Task(owner, theirs.ID); got.Prompt != editText {
		t.Errorf("prompt = %q; want the old text", got.Prompt)
	}
	if _, err := svc.Edit(queue, mine.ID, EditRequest{Task: ptr(editNewText)}); err != nil {
		t.Errorf("queue edit of its own task = %v; want it saved", err)
	}
	if _, err := svc.Edit(owner, mine.ID, EditRequest{Priority: ptr(model.PriorityLow)}); err != nil {
		t.Errorf("owner edit of a queue task = %v; want it saved", err)
	}
}

// see SCENARIOS IN-12
func testIN12StoreErrorKeepsOldText(t *testing.T) {
	ctx := context.Background()
	var armed bool
	fail := errors.New("disk full")
	st := storetest.OpenFile(t, storetest.Path(t), clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)),
		func(_ int, op string) error {
			if armed && strings.Contains(op, string(model.EventTaskEdited)) {
				return fail
			}
			return nil
		})
	svc := New(testConfig(), st)
	task := enqueueEditable(t, svc, ctx)
	armed = true
	if _, err := svc.Edit(ctx, task.ID, EditRequest{Task: ptr(editNewText)}); !errors.Is(err, fail) {
		t.Fatalf("Edit = %v; want the store error", err)
	}
	got, err := st.Task(ctx, task.ID)
	if err != nil || got.Prompt != editText || got.Revision != task.Revision {
		t.Errorf("task = %+v, %v; want the old text at the old revision", got, err)
	}
	if edits, err := st.TaskEdits(ctx, task.ID); err != nil || len(edits) != 0 {
		t.Errorf("edits = %+v, %v; want none", edits, err)
	}
}

// see SCENARIOS XP-22e
func testXP22eEditChecksTheGraphOfOpenWaits(t *testing.T) {
	svc, st := newService(t)
	ctx := context.Background()
	old := enqueueEditable(t, svc, ctx)
	a := enqueueEditable(t, svc, ctx)
	b := enqueueEditable(t, svc, ctx, a.ID)
	behind := enqueueEditable(t, svc, ctx, b.ID)
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, old.ID, model.TaskCanceled, "test"); err != nil {
			return err
		}
		return tx.SetTaskSupersededBy(ctx, old.ID, b.ID)
	}); err != nil {
		t.Fatalf("supersede: %v", err)
	}
	onOld := EditRequest{After: ptr([]model.TaskID{old.ID})}
	want := strings.Join([]string{string(a.ID), string(b.ID), string(a.ID)}, " -> ")
	if _, err := svc.Edit(ctx, a.ID, onOld); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
		t.Errorf("a wait on a task replaced by one that waits = %v; want ErrInvalid naming %s", err, want)
	}
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskAfter(ctx, a.ID, []model.TaskID{b.ID})
	}); err != nil {
		t.Fatalf("store an old circle: %v", err)
	}
	if _, err := svc.Edit(ctx, behind.ID, EditRequest{Task: ptr(editNewText)}); err != nil {
		t.Errorf("text edit of a task behind an old circle = %v; want it saved", err)
	}
	if _, err := svc.Edit(ctx, a.ID, EditRequest{Task: ptr(editNewText)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("text edit of a task on an old circle = %v; want ErrInvalid as before", err)
	}
}

func TestEdit(t *testing.T) {
	t.Run("IN-7_an_edit_keeps_id_and_place_and_keeps_the_old_text", testIN7EditKeepsIDAndHistory)
	t.Run("IN-8_a_started_or_ended_task_is_not_editable", testIN8StartedTaskIsNotEditable)
	t.Run("IN-10_the_intake_checks_run_on_the_new_values", testIN10IntakeChecksRunAgain)
	t.Run("IN-11_the_queue_token_edits_only_its_own_tasks", testIN11QueueTokenEditsOnlyItsOwn)
	t.Run("IN-12_a_store_error_keeps_the_old_text", testIN12StoreErrorKeepsOldText)
	t.Run("XP-22e_an_edit_checks_the_graph_of_open_waits", testXP22eEditChecksTheGraphOfOpenWaits)
}
