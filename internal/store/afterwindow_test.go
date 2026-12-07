package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

// awEvent inserts an event row with raw attrs, so a test can store one the model refuses.
func awEvent(t *testing.T, s *Store, typ model.EventType, task string, min int, from, to model.TaskState, attrs string) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), `INSERT INTO events (type, project, task_id, run_id, at, detail,
		from_state, to_state, actor, attrs) VALUES (?, ?, ?, '', ?, '', ?, ?, '', ?)`, string(typ), project, task,
		toDB(t0.Add(time.Duration(min)*time.Minute)), string(from), string(to), attrs); err != nil {
		t.Fatal(err)
	}
}

func seedAfterWindow(t *testing.T, s *Store) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task("a")); err != nil {
			return err
		}
		b := task("b")
		b.After = []model.TaskID{"a"}
		return tx.CreateTask(ctx, b)
	})
	awEvent(t, s, model.EventTaskState, "a", 1, model.TaskQueued, model.TaskRunning, "")
	awEvent(t, s, model.EventTaskState, "a", 2, model.TaskRunning, model.TaskGating, "")
	awEvent(t, s, model.EventGateVerdict, "a", 10, "", "", `{"verdict":"green"}`)
	awEvent(t, s, model.EventMerged, "a", 40, "", "", "")
	awEvent(t, s, model.EventTaskState, "a", 40, model.TaskPostMerge, model.TaskDone, "")
}

// TestAfterWindowDataSF42: see SCENARIOS SF-42. The store hands the edges and the events of the project to the
// computation; an event row it cannot read is an error, never a zero window.
func TestAfterWindowDataSF42(t *testing.T) {
	ctx := context.Background()
	since := t0.Add(-time.Hour)
	run := func(s *Store, project string) ([]stats.AfterEdgeRow, error) {
		in, err := s.AfterWindowData(ctx, project, since)
		if err != nil {
			return nil, err
		}
		rows, _ := stats.AfterWindows(in)
		return rows, nil
	}
	t.Run("SF-42_edges_and_events_of_the_project", func(t *testing.T) {
		s, _ := newStore(t)
		seedAfterWindow(t, s)
		rows, err := run(s, project)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].Child != "b" || rows[0].Parent != "a" || rows[0].WindowSeconds != 1800 {
			t.Errorf("rows = %+v, want one b-after-a row with a 1800 s window", rows)
		}
	})
	t.Run("SF-42_other_project_has_no_edges", func(t *testing.T) {
		s, _ := newStore(t)
		seedAfterWindow(t, s)
		rows, err := run(s, "other")
		if err != nil || len(rows) != 0 {
			t.Errorf("rows, err = %+v, %v; want none", rows, err)
		}
	})
	t.Run("SF-42_unreadable_event_row_is_an_error", func(t *testing.T) {
		for _, attrs := range []string{"{broken", `{"verdict":"purple"}`} {
			s, _ := newStore(t)
			seedAfterWindow(t, s)
			awEvent(t, s, model.EventGateVerdict, "a", 11, "", "", attrs)
			if _, err := run(s, project); !errors.Is(err, ErrCorrupt) {
				t.Errorf("attrs %q: err = %v, want ErrCorrupt", attrs, err)
			}
		}
	})
	t.Run("SF-42_unreadable_after_list_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		seedAfterWindow(t, s)
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET after_ids = 'not json' WHERE id = 'b'`); err != nil {
			t.Fatal(err)
		}
		if _, err := run(s, project); err == nil {
			t.Error("err = nil, want an unreadable after list")
		}
	})
}
