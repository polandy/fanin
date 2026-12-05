package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	redoTitle  = "redo"
	waitsTitle = "waits on t1"
)

// cancelWithDependent cancels t1 with no replacement, queues t2 after t1 and the redo t3.
func (e *ownerEnv) cancelWithDependent(t *testing.T) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: waitsTitle, Shape: model.ShapePR,
			After: []model.TaskID{"t1"}}); err != nil {
			return err
		}
		if err := tx.CreateTask(ctx, model.Task{ID: "t3", Project: projAlpha, Title: redoTitle, Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "obsolete")
	})
}

func TestSupersedeRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-48_supersede_points_the_canceled_task_at_its_replacement", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.cancelWithDependent(t)
		ack, err := e.c.Supersede(ctx, "t1", "t3", redoTitle)
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != wire.StatusOK || ack.Detail != detailSuperseded {
			t.Errorf("ack = %+v, want %s %q", ack, wire.StatusOK, detailSuperseded)
		}
		if task, err := e.st.Task(ctx, "t1"); err != nil || task.SupersededBy != "t3" {
			t.Errorf("t1 = %+v %v, want superseded by t3", task, err)
		}
		if evs := e.events(t, model.EventTaskSuperseded); len(evs) != 1 || evs[0].TaskID != "t1" {
			t.Errorf("task_superseded events %+v, want one for t1", evs)
		}
	})
	t.Run("CH-17_the_task_list_and_the_snapshot_show_the_resolved_wait", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.cancelWithDependent(t)
		if _, err := e.c.Supersede(ctx, "t1", "t3", ""); err != nil {
			t.Fatal(err)
		}
		ts, err := e.c.Tasks(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		snap, err := e.c.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for src, tasks := range map[string][]wire.Task{"tasks": ts.Tasks, "snapshot": snap.Tasks} {
			i := slices.IndexFunc(tasks, func(w wire.Task) bool { return w.ID == "t2" })
			if i < 0 || !slices.Equal(tasks[i].After, []string{"t3"}) {
				t.Errorf("%s: t2 = %+v, want after [t3]", src, tasks)
			}
		}
	})
	t.Run("OA-48_a_supersede_of_a_task_that_is_still_open_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.cancelWithDependent(t)
		_, err := e.c.Supersede(ctx, "t3", "t2", "")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
		if evs := e.events(t, model.EventTaskSuperseded); len(evs) != 0 {
			t.Errorf("task_superseded events %+v, want none", evs)
		}
	})
	t.Run("OA-48_a_supersede_without_a_replacement_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.cancelWithDependent(t)
		_, err := e.c.Supersede(ctx, "t1", "", "")
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("OA-48_supersede_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.cancelWithDependent(t)
		_, err := client.New(e.url, "", nil).Supersede(ctx, "t1", "t3", "")
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
		if evs := e.events(t, model.EventTaskSuperseded); len(evs) != 0 {
			t.Errorf("task_superseded events %+v, want none", evs)
		}
	})
}

func TestResolveAfterCycle(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-17_a_supersede_cycle_marks_only_its_dependent_and_the_answers_stay_200", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.cancelWithDependent(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			for _, tk := range []model.Task{{ID: "ca", Project: projAlpha, Title: "ca", Shape: model.ShapePR},
				{ID: "cb", Project: projAlpha, Title: "cb", Shape: model.ShapePR},
				{ID: "cd", Project: projAlpha, Title: "cd", Shape: model.ShapePR, After: []model.TaskID{"ca"}}} {
				if err := tx.CreateTask(ctx, tk); err != nil {
					return err
				}
			}
			for _, pair := range [][2]model.TaskID{{"ca", "cb"}, {"cb", "ca"}} {
				if err := tx.SetTaskState(ctx, pair[0], model.TaskCanceled, ""); err != nil {
					return err
				}
				if err := tx.SetTaskSupersededBy(ctx, pair[0], pair[1]); err != nil {
					return err
				}
			}
			return nil
		})
		check := func(t *testing.T, where string, ts []wire.Task) {
			t.Helper()
			marked := 0
			for _, tk := range ts {
				switch {
				case tk.ID == "cd":
					marked++
					if !strings.Contains(tk.AfterError, "cycle") || !slices.Equal(tk.After, []string{"ca"}) {
						t.Errorf("%s: cd after %v marked %q, want the raw [ca] marked with the cycle", where, tk.After,
							tk.AfterError)
					}
				case tk.AfterError != "":
					t.Errorf("%s: %s marked %q, want only cd marked", where, tk.ID, tk.AfterError)
				}
			}
			if marked != 1 {
				t.Errorf("%s lists cd %d times, want once", where, marked)
			}
		}
		list, err := e.c.Tasks(ctx, "")
		if err != nil {
			t.Fatalf("task list with a cycle = %v, want 200", err)
		}
		check(t, "task list", list.Tasks)
		snap, err := e.c.Snapshot(ctx)
		if err != nil {
			t.Fatalf("snapshot with a cycle = %v, want 200", err)
		}
		check(t, "snapshot", snap.Tasks)
		d, err := e.c.Task(ctx, "cd")
		if err != nil {
			t.Fatalf("task detail with a cycle = %v, want 200", err)
		}
		check(t, "task detail", []wire.Task{d.Task})
	})
}
