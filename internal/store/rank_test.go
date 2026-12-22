package store

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const rankMigration = "0063_task_rank.sql"

func rankOf(t *testing.T, s *Store, id model.TaskID) int64 {
	t.Helper()
	got, err := s.Task(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got.Rank
}

// queueIDs lists the project's tasks in rank order, ties by id.
func queueIDs(t *testing.T, s *Store) []model.TaskID {
	t.Helper()
	tasks, err := s.ProjectTasks(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(tasks, model.CompareRank)
	ids := make([]model.TaskID, len(tasks))
	for i, tk := range tasks {
		ids[i] = tk.ID
	}
	return ids
}

func move(t *testing.T, s *Store, id model.TaskID, place model.Placement, ref model.TaskID) error {
	t.Helper()
	return s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		return tx.MoveTask(ctx, id, place, ref)
	})
}

func setRanks(t *testing.T, s *Store, ranks map[model.TaskID]int64) {
	t.Helper()
	for id, r := range ranks {
		if _, err := s.db.ExecContext(context.Background(), `UPDATE tasks SET rank = ? WHERE id = ?`, r, string(id)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTaskRank(t *testing.T) {
	t.Run("CH-42_a_new_task_ranks_one_gap_after_the_highest_rank_of_its_project", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2", "t3")
		for i, id := range []model.TaskID{"t1", "t2", "t3"} {
			if got, want := rankOf(t, s, id), int64(i+1)*model.RankGap; got != want {
				t.Errorf("%s rank = %d, want %d", id, got, want)
			}
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			o := task("o1")
			o.Project = otherProject
			return tx.CreateTask(ctx, o)
		})
		if got := rankOf(t, s, "o1"); got != model.RankGap {
			t.Errorf("other project's first rank = %d, want %d", got, model.RankGap)
		}
	})

	t.Run("CH-42_the_migration_ranks_each_project_in_creation_order", func(t *testing.T) {
		ctx := context.Background()
		path := filepath.Join(t.TempDir(), "fanin.db")
		before := fstest.MapFS{}
		entries, err := fs.ReadDir(migrationFS, migrationDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() >= rankMigration {
				continue
			}
			data, err := fs.ReadFile(migrationFS, migrationDir+"/"+e.Name())
			if err != nil {
				t.Fatal(err)
			}
			before[migrationDir+"/"+e.Name()] = &fstest.MapFile{Data: data}
		}
		clk := clock.NewManual(t0)
		old, err := open(ctx, path, clk, before)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"t2", "t1", "t3"} {
			clk.Advance(1)
			insertPreRankTask(t, old, id, project, "", false, clk.Now())
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := open(ctx, path, clk, migrationFS)
		if err != nil {
			t.Fatal(err)
		}
		closeOnCleanup(t, s)
		for i, id := range []model.TaskID{"t2", "t1", "t3"} {
			if got, want := rankOf(t, s, id), int64(i+1)*model.RankGap; got != want {
				t.Errorf("%s rank = %d, want %d", id, got, want)
			}
		}
	})
}

func TestMoveTask(t *testing.T) {
	for _, tc := range []struct {
		name  string
		id    model.TaskID
		place model.Placement
		ref   model.TaskID
		want  []model.TaskID
		rank  int64
	}{
		{"OA-55_before_takes_the_midpoint_below_the_reference", "t4", model.PlaceBefore, "t2",
			[]model.TaskID{"t1", "t4", "t2", "t3"}, model.RankGap + model.RankGap/2},
		{"OA-55_after_takes_the_midpoint_above_the_reference", "t1", model.PlaceAfter, "t2",
			[]model.TaskID{"t2", "t1", "t3", "t4"}, 2*model.RankGap + model.RankGap/2},
		{"OA-55_top_takes_half_the_first_rank", "t3", model.PlaceTop, "",
			[]model.TaskID{"t3", "t1", "t2", "t4"}, model.RankGap / 2},
		{"OA-55_bottom_takes_one_gap_after_the_last", "t1", model.PlaceBottom, "",
			[]model.TaskID{"t2", "t3", "t4", "t1"}, 5 * model.RankGap},
		{"OA-55_after_the_last_task_takes_one_gap", "t1", model.PlaceAfter, "t4",
			[]model.TaskID{"t2", "t3", "t4", "t1"}, 5 * model.RankGap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1", "t2", "t3", "t4")
			if err := move(t, s, tc.id, tc.place, tc.ref); err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.want, queueIDs(t, s)); d != "" {
				t.Errorf("order (-want +got):\n%s", d)
			}
			if got := rankOf(t, s, tc.id); got != tc.rank {
				t.Errorf("%s rank = %d, want %d", tc.id, got, tc.rank)
			}
		})
	}

	t.Run("OA-55_without_a_gap_the_project_is_renumbered_with_gap_spacing", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2", "t3", "t4")
		setRanks(t, s, map[model.TaskID]int64{"t1": 10, "t2": 11, "t3": 12, "t4": 13})
		if err := move(t, s, "t4", model.PlaceBefore, "t2"); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]model.TaskID{"t1", "t4", "t2", "t3"}, queueIDs(t, s)); d != "" {
			t.Errorf("order (-want +got):\n%s", d)
		}
		ranks := map[model.TaskID]int64{}
		for _, id := range []model.TaskID{"t1", "t4", "t2", "t3"} {
			ranks[id] = rankOf(t, s, id)
		}
		if ranks["t1"] != model.RankGap || ranks["t2"] != 2*model.RankGap || ranks["t3"] != 3*model.RankGap ||
			ranks["t4"] != model.RankGap+model.RankGap/2 {
			t.Errorf("ranks = %v, want gap spacing and t4 at the midpoint below t2", ranks)
		}
	})

	t.Run("OA-55_duplicate_ranks_resolve_by_task_id", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2", "t3")
		setRanks(t, s, map[model.TaskID]int64{"t1": 5, "t2": 5, "t3": 5})
		if d := cmp.Diff([]model.TaskID{"t1", "t2", "t3"}, queueIDs(t, s)); d != "" {
			t.Errorf("order (-want +got):\n%s", d)
		}
		if err := move(t, s, "t3", model.PlaceBefore, "t2"); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]model.TaskID{"t1", "t3", "t2"}, queueIDs(t, s)); d != "" {
			t.Errorf("order after the move (-want +got):\n%s", d)
		}
	})

	t.Run("OA-55_a_write_error_mid_renumber_leaves_the_old_order", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2", "t3", "t4")
		setRanks(t, s, map[model.TaskID]int64{"t1": 10, "t2": 11, "t3": 12, "t4": 13})
		if _, err := s.db.ExecContext(context.Background(), `CREATE TRIGGER fail_rank BEFORE UPDATE OF rank ON tasks
			WHEN NEW.id = 't3' BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
			t.Fatal(err)
		}
		if err := move(t, s, "t4", model.PlaceBefore, "t2"); err == nil {
			t.Fatal("move succeeded, want the write error")
		}
		want := map[model.TaskID]int64{"t1": 10, "t2": 11, "t3": 12, "t4": 13}
		for id, r := range want {
			if got := rankOf(t, s, id); got != r {
				t.Errorf("%s rank = %d, want the old %d", id, got, r)
			}
		}
	})

	t.Run("OA-55_a_failed_lane_write_keeps_the_old_order", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2", "t3")
		for i, id := range []model.TaskID{"t1", "t2", "t3"} {
			if _, err := s.db.ExecContext(context.Background(), `UPDATE tasks SET fix_lane_seq = ? WHERE id = ?`,
				i+1, string(id)); err != nil {
				t.Fatal(err)
			}
		}
		rank := rankOf(t, s, "t3")
		if _, err := s.db.ExecContext(context.Background(), `CREATE TRIGGER fail_lane BEFORE UPDATE OF fix_lane_seq ON tasks
			WHEN NEW.id = 't2' BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
			t.Fatal(err)
		}
		if err := move(t, s, "t3", model.PlaceTop, ""); err == nil {
			t.Fatal("move succeeded, want the write error")
		}
		for i, id := range []model.TaskID{"t1", "t2", "t3"} {
			got, err := s.Task(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			if got.FixLaneSeq != int64(i+1) {
				t.Errorf("%s fix_lane_seq = %d, want the old %d", id, got.FixLaneSeq, i+1)
			}
		}
		if got := rankOf(t, s, "t3"); got != rank {
			t.Errorf("t3 rank = %d, want the old %d", got, rank)
		}
	})

	t.Run("OA-55_unknown_task_and_reference_are_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		if err := move(t, s, "nope", model.PlaceTop, ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown task: %v, want ErrNotFound", err)
		}
		if err := move(t, s, "t1", model.PlaceBefore, "nope"); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown reference: %v, want ErrNotFound", err)
		}
	})

	t.Run("OA-55_a_bad_placement_or_a_self_reference_is_invalid", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2")
		for name, err := range map[string]error{
			"unknown placement": move(t, s, "t1", "sideways", ""),
			"before nothing":    move(t, s, "t1", model.PlaceBefore, ""),
			"before itself":     move(t, s, "t1", model.PlaceBefore, "t1"),
		} {
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: %v, want ErrInvalid", name, err)
			}
		}
	})
}

// insertPreRankTask writes a queued task into a store migrated below rankMigration, which CreateTask cannot do.
func insertPreRankTask(t *testing.T, s *Store, id, project, prompt string, ownerTask bool, at time.Time) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), `INSERT INTO tasks (id, project, title, prompt, shape, state,
		owner_task, after_ids, owner_model, project_model, picked_model, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '[]', '', '', '', ?, ?)`, id, project, "title "+id,
		prompt, string(model.ShapePR), string(model.TaskQueued), boolToDB(ownerTask), toDB(at), toDB(at)); err != nil {
		t.Fatal(err)
	}
}

// otherProject is a project other than the one under test.
const otherProject = "other"
