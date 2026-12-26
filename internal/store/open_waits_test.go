package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// The tasks the tests of OpenWaits name most.
const owF1, owF2, owQ1 = "fanin-1", "fanin-2", "quill-1"

// waitTask creates a task of project that waits for after and moves it through states.
func waitTask(t *testing.T, s *Store, project, id string, after []model.TaskID, states ...model.TaskState) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		w := task(id)
		w.Project, w.After = project, after
		if err := tx.CreateTask(ctx, w); err != nil {
			return err
		}
		for _, st := range states {
			if err := tx.SetTaskState(ctx, w.ID, st, ""); err != nil {
				return err
			}
		}
		return nil
	})
}

func openWaits(t *testing.T, s *Store) (g model.WaitGraph) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
		g, err = tx.OpenWaits(ctx)
		return err
	})
	return g
}

// see SCENARIOS XP-22b
func TestXP_22b_open_waits_holds_the_waits_of_open_tasks_of_two_projects_and_none_of_final_ones(t *testing.T) {
	s, _ := newStore(t)
	on := []model.TaskID{owF1}
	waitTask(t, s, "fanin", owF1, nil)
	waitTask(t, s, "fanin", owF2, on, model.TaskBacklog)
	waitTask(t, s, "quill", owQ1, []model.TaskID{owF2, owF1})
	waitTask(t, s, "quill", "quill-2", on, model.TaskRunning)
	waitTask(t, s, "quill", "quill-3", on, model.TaskRunning, model.TaskGating)
	waitTask(t, s, "quill", "quill-4", on, model.TaskRunning, model.TaskFailed)
	waitTask(t, s, "quill", "quill-5", on, model.TaskRunning, model.TaskDone)
	waitTask(t, s, "fanin", "fanin-3", on, model.TaskCanceled)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskAfterLevels(ctx, "quill-3", on, on)
	})
	want := model.WaitGraph{Waits: map[model.TaskID][]model.TaskID{
		owF2: on, owQ1: {owF2, owF1}, "quill-2": on, "quill-3": on, "quill-4": on,
	}, Replaced: map[model.TaskID]model.TaskID{}}
	if d := cmp.Diff(want, openWaits(t, s)); d != "" {
		t.Errorf("OpenWaits (-want +got):\n%s", d)
	}
}

// see SCENARIOS XP-22c
func TestXP_22c_replaced_is_read_for_an_archived_task(t *testing.T) {
	s, b := oldTask(t)
	waitTask(t, s, "quill", owQ1, []model.TaskID{aOld})
	waitTask(t, s, "fanin", owF1, nil, model.TaskCanceled)
	waitTask(t, s, "fanin", owF2, nil, model.TaskRunning, model.TaskFailed)
	waitTask(t, s, "fanin", "fanin-3", nil, model.TaskRunning, model.TaskFailed, model.TaskQueued)
	for id, by := range map[model.TaskID]model.TaskID{owF1: owF2, owF2: owQ1, "fanin-3": owQ1} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskSupersededBy(ctx, id, by) })
	}
	mustArchive(t, s, b)
	if got, ok := openWaits(t, s).Replaced[aOld]; ok {
		t.Errorf("Replaced[%s] = %q for a done task; want none", aOld, got)
	}
	if _, err := s.db.ExecContext(context.Background(), `UPDATE task_tombstones SET state = ?, superseded_by = 'fanin-1'
		WHERE id = ?`, string(model.TaskCanceled), aOld); err != nil {
		t.Fatal(err)
	}
	g := openWaits(t, s)
	want := map[model.TaskID]model.TaskID{aOld: owF1, owF1: owF2, owF2: owQ1}
	if d := cmp.Diff(want, g.Replaced); d != "" {
		t.Errorf("Replaced (-want +got; the retried fanin-3 stands for itself):\n%s", d)
	}
	if d := cmp.Diff([]model.TaskID{owQ1, owQ1}, g.Circle(owQ1)); d != "" {
		t.Errorf("Circle over the archived task (-want +got):\n%s", d)
	}
}

// see SCENARIOS XP-22d
func TestXP_22d_a_malformed_after_ids_of_any_open_task_fails_open_waits_and_names_the_task(t *testing.T) {
	s, _ := newStore(t)
	waitTask(t, s, "fanin", owF1, nil)
	waitTask(t, s, "quill", owQ1, []model.TaskID{owF1})
	waitTask(t, s, "harbor", "harbor-1", nil, model.TaskCanceled)
	breakAfter := func(id string) {
		if _, err := s.db.ExecContext(context.Background(), `UPDATE tasks SET after_ids = '["x' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
	breakAfter("harbor-1")
	if g := openWaits(t, s); len(g.Waits) != 1 {
		t.Errorf("Waits = %v; want quill-1 only, the final harbor-1 is not read", g.Waits)
	}
	breakAfter(owQ1)
	err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		g, err := tx.OpenWaits(ctx)
		if g.Waits != nil || g.Replaced != nil {
			t.Errorf("graph = %+v next to an error; want none", g)
		}
		return err
	})
	if !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), owQ1) {
		t.Errorf("OpenWaits = %v; want ErrCorrupt naming quill-1", err)
	}
}

// see SCENARIOS XP-22d
func TestXP_22d_an_unreadable_table_fails_open_waits(t *testing.T) {
	for _, table := range []string{"tasks", "task_tombstones"} {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			if _, err := tx.tx.ExecContext(ctx, `ALTER TABLE `+table+` RENAME TO gone`); err != nil {
				t.Fatal(err)
			}
			_, err := tx.OpenWaits(ctx)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "open waits") {
			t.Errorf("OpenWaits without %s = %v; want an error that names the read", table, err)
		}
	}
}
