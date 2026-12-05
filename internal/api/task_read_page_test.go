package api

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestUIR10TaskReadForThePage: the task page reads the whole title and a done task's PR link (SCENARIOS UI-R10).
func TestUIR10TaskReadForThePage(t *testing.T) {
	long := strings.Repeat("a long title word ", 8) + "end"
	cut := long[:80]
	e, _ := newVerdictEnv(t, testLinks)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: cut, Prompt: long + "\nthe rest",
			Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
			if err := tx.SetTaskState(ctx, "t1", st, ""); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "t1",
			Detail: structured(t, model.GateVerdict{Gate: "github", State: model.VerdictGreen, Ready: true, PR: 7, Repo: "o/r", Summary: "ok"})})
		return err
	})
	got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	if got.Task.Title != long {
		t.Errorf("UI-R10 title = %q, want the whole first line %q", got.Task.Title, long)
	}
	if got.Task.PRURL != "https://forge.example/o/r/pull/7" || got.Task.GateVerdict == nil {
		t.Errorf("UI-R10 done task = %+v, want its verdict and PR link", got.Task)
	}
}

// TestUIR10TaskReadKeepsAnotherTitle keeps a title that is not the prompt's first line (SCENARIOS UI-R10).
func TestUIR10TaskReadKeepsAnotherTitle(t *testing.T) {
	e := newEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "Issue 12: fix it", Prompt: "different text",
			Shape: model.ShapePR})
	})
	got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	if got.Task.Title != "Issue 12: fix it" {
		t.Errorf("UI-R10 title = %q, want the stored one", got.Task.Title)
	}
}
