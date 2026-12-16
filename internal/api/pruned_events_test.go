package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// prunedTask ends one task, prunes its events past the default window and appends one later event, so its history
// is a pruned stretch and what came after; it returns the task and how many events were pruned.
func prunedTask(t *testing.T, e *env) (string, int) {
	t.Helper()
	ctx := context.Background()
	id := endTasks(t, e, projAlpha, "p", 1, model.TaskDone)[0]
	if _, err := e.st.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(model.DefaultEventRetention + model.Day)
	now := e.clk.Now()
	got, err := e.st.PruneEvents(ctx, store.EventPrune{Before: now.Add(-model.DefaultEventRetention), Tasks: 1})
	if err != nil || got.Tasks != 1 {
		t.Fatalf("PruneEvents = %+v, %v; want the task pruned", got, err)
	}
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: model.TaskID(id),
			Detail: "after"})
		return err
	})
	return id, got.TaskEvents
}

// TestPrunedEventsOB39: see SCENARIOS OB-39. The task detail and the JSON event page say how many older events the
// retention pass pruned, so a reader sees the gap instead of a silently short history.
func TestPrunedEventsOB39(t *testing.T) {
	e := newEnv(t)
	id, pruned := prunedTask(t, e)
	c := client.New(e.srv.URL, ownerToken, nil)
	ctx := context.Background()
	t.Run("OB-39_the_detail_names_the_pruned_events", func(t *testing.T) {
		d, err := c.Task(ctx, id)
		if err != nil || d.EventsPruned != pruned || len(d.Events) != 1 {
			t.Errorf("detail = %d pruned, %d events, %v; want %d pruned and the later event", d.EventsPruned,
				len(d.Events), err, pruned)
		}
	})
	t.Run("OB-39_the_first_page_names_them_and_a_page_after_them_does_not", func(t *testing.T) {
		p, err := c.TaskEvents(ctx, id, 0, "")
		if err != nil || p.EventsPruned != pruned || len(p.Events) != 1 {
			t.Fatalf("first page = %+v, %v; want %d pruned and the later event", p, err, pruned)
		}
		after, err := c.TaskEvents(ctx, id, 0, eventsCursor(p.Events[0].Seq-1))
		if err != nil || after.EventsPruned != 0 {
			t.Errorf("page after the pruned stretch = %+v, %v; want no notice", after, err)
		}
	})
	t.Run("OB-39_a_task_never_pruned_carries_no_notice", func(t *testing.T) {
		other := endTasks(t, e, projAlpha, "q", 1, model.TaskDone)[0]
		d, err := c.Task(ctx, other)
		if err != nil || d.EventsPruned != 0 || len(d.Events) == 0 {
			t.Errorf("detail = %d pruned, %d events, %v; want no notice", d.EventsPruned, len(d.Events), err)
		}
	})
	t.Run("OB-39_an_unreadable_mark_fails_closed", func(t *testing.T) {
		fc := serveSource(t, failingPruned{Store: e.st})
		for name, read := range map[string]func() error{
			"detail": func() error { _, err := fc.Task(ctx, id); return err },
			"page":   func() error { _, err := fc.TaskEvents(ctx, id, 0, ""); return err },
		} {
			var apiErr *client.Error
			if err := read(); !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError ||
				apiErr.Code != wire.CodeInternal {
				t.Errorf("%s with an unreadable prune mark: %v, want a 500 internal", name, err)
			}
		}
	})
}

// failingPruned is a store whose prune marks cannot be read.
type failingPruned struct{ *store.Store }

func (failingPruned) PrunedEvents(context.Context, model.TaskID) (store.PrunedMark, bool, error) {
	return store.PrunedMark{}, false, errStore
}
