package intake

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// canceledTask queues a task and cancels it.
func canceledTask(t *testing.T, svc *Service, st *store.Store) model.TaskID {
	t.Helper()
	ctx := context.Background()
	old, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "old"})
	if err != nil {
		t.Fatalf("Enqueue old: %v", err)
	}
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, old.ID, model.TaskCanceled, "obsolete")
	}); err != nil {
		t.Fatal(err)
	}
	return old.ID
}

func TestReplaces(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-49_add_with_replaces_sets_superseded_by_of_the_old_task", func(t *testing.T) {
		svc, st := newService(t)
		old := canceledTask(t, svc, st)
		got, err := svc.Enqueue(model.WithActor(ctx, "andy"), TaskRequest{Project: projGH, Task: "new", Replaces: string(old)})
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		o, err := st.Task(ctx, old)
		if err != nil || o.SupersededBy != got.ID {
			t.Errorf("old = %+v, %v; want superseded by %s", o, err, got.ID)
		}
		evs, err := st.Events(ctx, old)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(evs[len(evs)-1].Detail, string(got.ID)) || evs[len(evs)-1].Type != model.EventTaskSuperseded ||
			evs[len(evs)-1].Actor != "andy" {
			t.Errorf("last event of old = %+v; want task_superseded by andy naming %s", evs[len(evs)-1], got.ID)
		}
	})
	for name, replaces := range map[string]func(t *testing.T, svc *Service, st *store.Store) string{
		"an_unknown_task": func(*testing.T, *Service, *store.Store) string { return "no-such-task" },
		"a_live_task": func(t *testing.T, svc *Service, _ *store.Store) string {
			live, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "live"})
			if err != nil {
				t.Fatal(err)
			}
			return string(live.ID)
		},
	} {
		t.Run("OA-49_replaces_of_"+name+"_queues_nothing", func(t *testing.T) {
			svc, st := newService(t)
			old := replaces(t, svc, st)
			before := openTasks(t, st)
			_, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "new", Replaces: old})
			if !errors.Is(err, ErrInvalid) || !errors.Is(err, owner.ErrBadReplacement) || !strings.Contains(err.Error(), old) {
				t.Errorf("err = %v; want %v and %v naming %s", err, ErrInvalid, owner.ErrBadReplacement, old)
			}
			if d := cmp.Diff(before, openTasks(t, st)); d != "" {
				t.Errorf("tasks changed (-before +after):\n%s", d)
			}
		})
	}
	t.Run("CH-18_a_chain_line_with_replaces_supersedes_the_old_task", func(t *testing.T) {
		svc, st := newService(t)
		old := canceledTask(t, svc, st)
		reqs, err := ChainRequests(projGH, "redo.chain", strings.NewReader("opus|do it again|replaces="+string(old)+"\nsonnet|then this\n"))
		if err != nil {
			t.Fatalf("ChainRequests: %v", err)
		}
		if reqs[0].Replaces != string(old) || reqs[0].Task != "do it again" || reqs[1].Replaces != "" {
			t.Fatalf("requests = %+v; want replaces only on the first, cut from its text", reqs)
		}
		if _, _, err := Import(ctx, svc, reqs); err != nil {
			t.Fatalf("Import: %v", err)
		}
		if o, err := st.Task(ctx, old); err != nil || o.SupersededBy != "alpha-redo-1" {
			t.Errorf("old = %+v, %v; want superseded by alpha-redo-1", o, err)
		}
	})
	t.Run("CH-18_an_empty_replaces_names_the_line", func(t *testing.T) {
		_, err := ChainRequests(projGH, "redo.chain", strings.NewReader("opus|ok\nopus|again|replaces=\n"))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "line 2") {
			t.Errorf("err = %v; want ErrInvalid naming line 2", err)
		}
	})
}
