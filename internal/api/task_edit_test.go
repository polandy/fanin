package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	editKind  = "claude"
	editModel = "opus"
	editText  = "add the edit route to the API with tests for the queued and the started task"
	editNew   = "add the edit route to the API and the CLI with tests for every refusal path"
)

// startEditAPI serves the task routes over a real store and intake; it returns the owner and the queue client.
func startEditAPI(t *testing.T) (*store.Store, *client.Client, *client.Client) {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	cfg := config.Config{
		Forges:      map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{editKind: {Runtime: config.RuntimeHerdr, Models: []string{editModel}}},
		Projects:    []config.Project{{Name: projAlpha, Forge: "gh", WorkerKind: editKind}},
	}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, QueueToken: queueToken, Clock: clock.NewManual(t0),
		Registry: reg, Projects: fixed(configured), Intake: intake.New(cfg, st)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return st, client.New(srv.URL, ownerToken, nil), client.New(srv.URL, queueToken, nil)
}

func addEditable(t *testing.T, c *client.Client) wire.Task {
	t.Helper()
	got, err := c.AddTask(context.Background(), wire.TaskRequest{AcceptWarnings: true, Project: projAlpha, Task: editText})
	if err != nil {
		t.Fatalf("AddTask: %v", err)
	}
	return got
}

func wantEditStatus(t *testing.T, err error, status int, says string) {
	t.Helper()
	var ce *client.Error
	if !errors.As(err, &ce) || ce.Status != status || !strings.Contains(ce.Message, says) {
		t.Errorf("err = %v; want status %d saying %q", err, status, says)
	}
}

// see SCENARIOS IN-7
func TestPatchTaskEditsAQueuedTaskIN7(t *testing.T) {
	_, owner, _ := startEditAPI(t)
	ctx := context.Background()
	task := addEditable(t, owner)
	text, prio := editNew, string(model.PriorityHigh)
	got, err := owner.EditTask(ctx, task.ID, wire.EditTaskRequest{Task: &text, Priority: &prio})
	if err != nil {
		t.Fatalf("EditTask: %v", err)
	}
	want := []string{model.EditFieldText, model.EditFieldTitle, model.EditFieldPriority}
	if !slices.Equal(got.Fields, want) || got.Task.ID != task.ID || got.Task.Prompt != editNew ||
		got.Task.Priority != prio || !got.Task.Editable || len(got.Warnings) != 0 {
		t.Errorf("EditTask = %+v; want fields %q on the same id, editable, no warnings", got, want)
	}
	d, err := owner.Task(ctx, task.ID)
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	if !d.Task.Editable || len(d.Edits) != 1 || d.Edits[0].Before.Text != editText ||
		d.Edits[0].Actor != model.ActorOwner || !slices.Equal(d.Edits[0].Fields, want) {
		t.Errorf("detail = editable %v, edits %+v; want one edit keeping the old text", d.Task.Editable, d.Edits)
	}
	if !slices.ContainsFunc(d.Events, func(e wire.Event) bool { return e.Type == string(model.EventTaskEdited) }) {
		t.Errorf("events = %+v; want task_edited", d.Events)
	}
	snap, err := owner.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if i := slices.IndexFunc(snap.Tasks, func(x wire.Task) bool { return x.ID == task.ID }); i < 0 ||
		!snap.Tasks[i].Editable {
		t.Errorf("snapshot tasks = %+v; want %s editable", snap.Tasks, task.ID)
	}
}

// see SCENARIOS IN-8, IN-10
func TestPatchTaskRefusalsIN8IN10(t *testing.T) {
	st, owner, _ := startEditAPI(t)
	ctx := context.Background()
	started := addEditable(t, owner)
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: model.RunID(started.ID + "-run-1"), TaskID: model.TaskID(started.ID),
			Number: 1})
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	a := addEditable(t, owner)
	b, err := owner.AddTask(ctx, wire.TaskRequest{AcceptWarnings: true, Project: projAlpha, Task: editText, After: []string{a.ID}})
	if err != nil {
		t.Fatalf("AddTask: %v", err)
	}
	text, cycle, bad := editNew, []string{b.ID}, "urgent"
	for _, tc := range []struct {
		name   string
		id     string
		req    wire.EditTaskRequest
		status int
		says   string
	}{
		{"IN-8_started", started.ID, wire.EditTaskRequest{Task: &text}, http.StatusConflict, "--replacement"},
		{"IN-10_cycle", a.ID, wire.EditTaskRequest{After: &cycle}, http.StatusBadRequest, a.ID + " -> " + b.ID},
		{"IN-10_priority", a.ID, wire.EditTaskRequest{Priority: &bad}, http.StatusBadRequest, "priority"},
		{"unknown_task", "alpha-404", wire.EditTaskRequest{Task: &text}, http.StatusNotFound, "alpha-404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := owner.EditTask(ctx, tc.id, tc.req)
			wantEditStatus(t, err, tc.status, tc.says)
		})
	}
	d, err := owner.Task(ctx, started.ID)
	if err != nil || d.Task.Editable || d.Task.Prompt != editText {
		t.Errorf("started task = %+v, %v; want it not editable with the old text", d.Task, err)
	}
}

// see SCENARIOS IN-11
func TestPatchTaskQueueTokenEditsOnlyItsOwnIN11(t *testing.T) {
	_, owner, queue := startEditAPI(t)
	ctx := context.Background()
	theirs := addEditable(t, owner)
	mine := addEditable(t, queue)
	text := editNew
	_, err := queue.EditTask(ctx, theirs.ID, wire.EditTaskRequest{Task: &text})
	wantEditStatus(t, err, http.StatusForbidden, "owner token")
	if got, err := queue.EditTask(ctx, mine.ID, wire.EditTaskRequest{Task: &text}); err != nil ||
		got.Task.Prompt != editNew {
		t.Errorf("queue edit of its own task = %+v, %v; want it saved", got, err)
	}
}
