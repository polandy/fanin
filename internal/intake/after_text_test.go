package intake

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const skeletonText = "feat(tui): skeleton"

const needsSkeleton = "feat(tui): slice 2\n\nNeeds slice 1 (feat(tui): skeleton) on main."

// wantStartedRefusal checks err is the refusal that names id and the started level.
func wantStartedRefusal(t *testing.T, how string, err error, id model.TaskID) {
	t.Helper()
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), string(id)) || !strings.Contains(err.Error(), "@started") {
		t.Errorf("%s = %v; want ErrInvalid naming %s and @started", how, err, id)
	}
}

func TestIN30WaitLevel(t *testing.T) {
	ctx := context.Background()
	started := func(id model.TaskID) TaskRequest {
		return TaskRequest{Project: projGH, Task: needsSkeleton, After: []model.TaskID{id}, AfterStarted: []model.TaskID{id}}
	}
	t.Run("IN-30_add_check_and_lint_refuse_a_started_wait_and_queue_a_merge_wait", func(t *testing.T) {
		svc, st := newService(t)
		first, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: skeletonText})
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		_, err = svc.Enqueue(ctx, started(first.ID))
		wantStartedRefusal(t, "Enqueue", err, first.ID)
		wantStartedRefusal(t, "Lint", svc.Lint(ctx, started(first.ID)), first.ID)
		_, err = svc.Check(ctx, started(first.ID))
		wantStartedRefusal(t, "Check", err, first.ID)
		if n := len(openTasks(t, st)); n != 1 {
			t.Errorf("open tasks = %d; want 1: a refused add queues nothing", n)
		}
		merged := TaskRequest{Project: projGH, Task: needsSkeleton, After: []model.TaskID{first.ID}}
		if _, err := svc.Enqueue(ctx, merged); err != nil {
			t.Errorf("Enqueue with a merge wait = %v; want queued", err)
		}
		if n := len(openTasks(t, st)); n != 2 {
			t.Errorf("open tasks = %d; want 2", n)
		}
	})
	t.Run("IN-30_a_text_naming_nobody_may_wait_at_started", func(t *testing.T) {
		svc, _ := newService(t)
		first, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: skeletonText})
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		r := started(first.ID)
		r.Task = "feat(tui): unrelated work"
		if _, err := svc.Enqueue(ctx, r); err != nil {
			t.Errorf("Enqueue = %v; want queued", err)
		}
	})
	t.Run("IN-30_edit_refuses_a_started_wait_for_a_named_task", func(t *testing.T) {
		svc, _ := newService(t)
		first, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: skeletonText})
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		other := enqueueEditable(t, svc, ctx)
		_, err = svc.Edit(ctx, other.ID, EditRequest{Task: ptr(needsSkeleton), After: &[]model.TaskID{first.ID},
			AfterStarted: []model.TaskID{first.ID}})
		wantStartedRefusal(t, "Edit", err, first.ID)
		if _, err := svc.Edit(ctx, other.ID, EditRequest{Task: ptr(needsSkeleton), After: &[]model.TaskID{first.ID}}); err != nil {
			t.Errorf("Edit with a merge wait = %v; want applied", err)
		}
		_, err = svc.Edit(ctx, other.ID, EditRequest{After: &[]model.TaskID{first.ID}, AfterStarted: []model.TaskID{first.ID}})
		wantStartedRefusal(t, "Edit of the level only", err, first.ID)
	})
	t.Run("IN-30_import_refuses_a_started_wait_on_an_earlier_line", func(t *testing.T) {
		svc, st := thinService(t, false)
		file := "opus|Add the fetch retry\nopus|Needs Add the fetch retry on main|after=alpha-batch-1@started\n"
		added, _, err := Import(ctx, svc, chainOf(t, file, false))
		wantStartedRefusal(t, "Import", err, "alpha-batch-1")
		if ts := openTasks(t, st); added != 0 || len(ts) != 0 {
			t.Errorf("added = %d, tasks = %v; want none", added, ts)
		}
		ok := "opus|Add the fetch retry\nopus|Needs Add the fetch retry on main|after=alpha-batch-1\n"
		if added, _, err := Import(ctx, svc, chainOf(t, ok, false)); err != nil || added != 2 {
			t.Errorf("Import verified = %d, %v; want 2, nil", added, err)
		}
	})
}
