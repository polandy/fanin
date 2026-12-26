package notify_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// The relay test tasks.
const (
	taskFailed model.TaskID = "t-1"
	taskReady  model.TaskID = "t-2"
	taskStuck  model.TaskID = "t-3"
	taskAsked  model.TaskID = "t-4"
)

// chanNotifier hands each note to a channel.
type chanNotifier struct{ notes chan notify.Note }

func (c chanNotifier) Notify(_ context.Context, n notify.Note) error { c.notes <- n; return nil }

// TestRelay see SCENARIOS OA-38, OA-99: owner events in the store become one note each, with a priority; a worker
// decision becomes none.
func TestRelay(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, clock.NewManual(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)))
	tx := func(f func(ctx context.Context, tx *store.Tx) error) {
		t.Helper()
		if err := st.Transition(ctx, f); err != nil {
			t.Fatalf("Transition: %v", err)
		}
	}
	for _, id := range []model.TaskID{taskFailed, taskReady, taskStuck, taskAsked} {
		tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: id, Project: project, Shape: model.ShapePR, State: model.TaskRunning})
		})
	}
	out := chanNotifier{notes: make(chan notify.Note, 16)}
	r, err := notify.NewRelay(ctx, st, out, slog.Default())
	if err != nil {
		t.Fatalf("NewRelay: %v", err)
	}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { r.Run(rctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	// OA-99: a worker decision is no owner item, so it sends no note; the failed task's note comes first.
	tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AddDecision(ctx, model.Decision{TaskID: taskReady, RunID: "r1", Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches"})
		return err
	})
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, taskFailed, model.TaskFailed, "tests red")
	})
	tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, TaskID: taskReady, Detail: model.ReadyVerdictPrefix + "#7: all green"})
		return err
	})
	tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, TaskID: taskReady, Detail: "red #7: ci failed"})
		return err
	})
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, taskStuck, model.TaskNeedsOwner, "stuck")
	})
	// t-4 asks a question: the question's own note covers it, so needs_owner adds none.
	tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, taskAsked, model.TaskNeedsOwner, "asked"); err != nil {
			return err
		}
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskAsked, Question: "which db?", Options: []model.Option{{Label: "sqlite"}, {Label: "postgres"}}})
		return err
	})
	var holdID string
	tx(func(ctx context.Context, tx *store.Tx) error {
		var err error
		holdID, err = tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldCI, FixTask: taskFailed, Reason: "main red"})
		return err
	})
	tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, holdID) })

	want := []notify.Note{
		{Project: project, TaskID: taskFailed, Text: "tests red", Priority: notify.PriorityHigh, Key: notify.TaskKey(taskFailed), State: string(model.TaskFailed)},
		{Project: project, TaskID: taskReady, Text: "PR #7 is ready for your go: all green", Priority: notify.PriorityDefault, Key: notify.TaskKey(taskReady), State: "ready"},
		{Project: project, TaskID: taskStuck, Text: "stuck", Priority: notify.PriorityHigh, Key: notify.TaskKey(taskStuck), State: notify.StateNeedsOwner},
		{Project: project, TaskID: taskFailed, Text: "ci hold set: main red", Priority: notify.PriorityHigh, Key: "hold/" + project + "/" + holdID, State: "hold_set"},
		{Project: project, TaskID: taskFailed, Text: "ci hold lifted", Priority: notify.PriorityLow, Key: "hold/" + project + "/" + holdID, State: "hold_lifted"},
	}
	var got []notify.Note
	for range want {
		got = append(got, <-out.notes)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("notes mismatch (-want +got):\n%s", diff)
	}
}

// TestRelayUndriven see SCENARIOS WD-30: an undriven event is one high note; the driven event that ends it is none.
func TestRelayUndriven(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, clock.NewManual(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)))
	tx := func(f func(ctx context.Context, tx *store.Tx) error) {
		t.Helper()
		if err := st.Transition(ctx, f); err != nil {
			t.Fatalf("Transition: %v", err)
		}
	}
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: taskStuck, Project: project, Shape: model.ShapePR, State: model.TaskRunning})
	})
	out := chanNotifier{notes: make(chan notify.Note, 16)}
	r, err := notify.NewRelay(ctx, st, out, slog.Default())
	if err != nil {
		t.Fatalf("NewRelay: %v", err)
	}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { r.Run(rctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	tx(func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: project, TaskID: taskStuck,
			Detail: "nothing drives it", Attrs: model.Attrs{model.AttrRepair: string(model.RepairResume),
				model.AttrTaskState: string(model.TaskRunning)}}); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDriven, Project: project, TaskID: taskStuck,
			Detail: "driver back: run", Attrs: model.Attrs{model.AttrDriver: string(model.DriverRun)}})
		return err
	})
	// The hold set after both is the positive signal that the driven event sent nothing.
	tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldCI, FixTask: taskStuck, Reason: "main red"})
		return err
	})
	want := notify.Note{Project: project, TaskID: taskStuck, Priority: notify.PriorityHigh, Key: notify.TaskKey(taskStuck),
		State: "undriven", Text: "nothing drives it; repair: fanin task repair " + string(taskStuck)}
	if diff := cmp.Diff(want, <-out.notes); diff != "" {
		t.Errorf("undriven note (-want +got):\n%s", diff)
	}
	if n := <-out.notes; n.State != "hold_set" {
		t.Errorf("next note = %+v, want the hold note", n)
	}
}

func TestQuestionsOA7(t *testing.T) {
	c := chanNotifier{notes: make(chan notify.Note, 1)}
	q := model.OwnerQuestion{Cause: model.StopOther, TaskID: taskFailed, Question: "ship it?"}
	if err := (notify.Questions{N: c}).NotifyQuestion(context.Background(), "p", "q-1", q); err != nil {
		t.Fatal(err)
	}
	want := notify.Note{Project: "p", TaskID: taskFailed, Text: "ship it?", Priority: notify.PriorityHigh,
		Key: notify.TaskKey(taskFailed), State: notify.QuestionState("q-1")}
	if diff := cmp.Diff(want, <-c.notes); diff != "" {
		t.Errorf("note (-want +got):\n%s", diff)
	}
}
