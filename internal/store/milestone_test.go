package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const msOne = model.MilestoneID(project + "-m1")

func createMilestone(t *testing.T, s *Store, proj, title string) model.Milestone {
	t.Helper()
	var m model.Milestone
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		m, err = tx.CreateMilestone(ctx, model.Milestone{Project: proj, Title: title, Goal: "goal of " + title})
		return err
	})
	return m
}

func TestMilestoneStore(t *testing.T) {
	ctx := context.Background()
	t.Run("MS-1_create_numbers_per_project_and_reads_back", func(t *testing.T) {
		s, _ := newStore(t)
		a := createMilestone(t, s, project, "search")
		b := createMilestone(t, s, project, "export")
		c := createMilestone(t, s, projectB, "login")
		if a.ID != msOne || b.ID != project+"-m2" || c.ID != projectB+"-m1" || a.State != model.MilestonePlanned {
			t.Fatalf("ids = %s %s %s, state %s; want per-project numbers, planned", a.ID, b.ID, c.ID, a.State)
		}
		got, err := s.Milestone(ctx, a.ID)
		if err != nil || got.Title != "search" || got.Goal != "goal of search" || !got.CreatedAt.Equal(t0) {
			t.Errorf("Milestone = %+v, %v; want search with its goal", got, err)
		}
		if all, err := s.Milestones(ctx, project); err != nil || len(all) != 2 {
			t.Errorf("Milestones(%s) = %d, %v; want 2", project, len(all), err)
		}
		if all, err := s.Milestones(ctx, ""); err != nil || len(all) != 3 {
			t.Errorf("Milestones(all) = %d, %v; want 3", len(all), err)
		}
		if _, err := s.Milestone(ctx, "nope-m1"); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown milestone err = %v; want ErrNotFound", err)
		}
	})
	t.Run("MS-1_reads_inside_a_transaction_match_the_store", func(t *testing.T) {
		s, _ := newStore(t)
		createMilestone(t, s, project, "search")
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskMilestone(ctx, "t1", msOne); err != nil {
				return err
			}
			m, err := tx.Milestone(ctx, msOne)
			if err != nil || m.Title != "search" {
				t.Errorf("Tx.Milestone = %+v, %v; want search", m, err)
			}
			tasks, err := tx.MilestoneTasks(ctx, msOne)
			if err != nil || len(tasks) != 1 || tasks[0].ID != "t1" {
				t.Errorf("Tx.MilestoneTasks = %+v, %v; want t1", tasks, err)
			}
			return nil
		})
	})
	t.Run("MS-1_a_corrupt_state_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		createMilestone(t, s, project, "search")
		if _, err := s.db.ExecContext(ctx, `UPDATE milestones SET state = 'nap'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Milestones(ctx, project); !errors.Is(err, ErrCorrupt) {
			t.Errorf("Milestones err = %v; want ErrCorrupt", err)
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, _, err := tx.OpenMilestone(ctx, project)
			return err
		})
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("OpenMilestone err = %v; want ErrCorrupt", err)
		}
	})
	t.Run("MS-1_an_unreadable_store_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Milestones(ctx, project); err == nil {
			t.Error("Milestones on a closed store = nil, want an error")
		}
		if _, err := s.MilestoneTasks(ctx, msOne); err == nil {
			t.Error("MilestoneTasks on a closed store = nil, want an error")
		}
	})
	t.Run("MS-1_create_without_a_title_is_invalid", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.CreateMilestone(ctx, model.Milestone{Project: project})
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("err = %v; want ErrInvalid", err)
		}
	})
	t.Run("MS-2_state_moves_stamp_and_a_second_open_one_is_refused", func(t *testing.T) {
		s, clk := newStore(t)
		createMilestone(t, s, project, "search")
		createMilestone(t, s, project, "export")
		clk.Advance(1)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetMilestoneState(ctx, msOne, model.MilestoneActive, "")
		})
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetMilestoneState(ctx, project+"-m2", model.MilestoneActive, "")
		})
		if !errors.Is(err, ErrMilestoneOpen) {
			t.Errorf("second activation err = %v; want ErrMilestoneOpen", err)
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetMilestoneState(ctx, msOne, model.MilestonePlanned, "")
		})
		if !errors.Is(err, model.ErrTransition) {
			t.Errorf("active -> planned err = %v; want ErrTransition", err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			m, ok, err := tx.OpenMilestone(ctx, project)
			if err != nil || !ok || m.ID != msOne {
				t.Errorf("OpenMilestone = %s %v %v; want %s", m.ID, ok, err, msOne)
			}
			return tx.SetMilestoneState(ctx, msOne, model.MilestoneClosed, "dropped")
		})
		got, err := s.Milestone(ctx, msOne)
		if err != nil || got.ActivatedAt.IsZero() || got.ClosedAt.IsZero() || got.State != model.MilestoneClosed {
			t.Errorf("closed = %+v, %v; want activation and close stamped", got, err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if _, ok, err := tx.OpenMilestone(ctx, project); err != nil || ok {
				t.Errorf("OpenMilestone after close = %v %v; want none", ok, err)
			}
			return tx.SetMilestoneState(ctx, project+"-m2", model.MilestoneActive, "")
		})
	})
	t.Run("MS-13_report_and_retro_are_recorded", func(t *testing.T) {
		s, _ := newStore(t)
		createMilestone(t, s, project, "search")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetMilestoneReport(ctx, msOne, "report.md", 2); err != nil {
				return err
			}
			return tx.SetMilestoneRetro(ctx, msOne, "retro text")
		})
		got, err := s.Milestone(ctx, msOne)
		if err != nil || got.Report != "report.md" || got.Rounds != 2 || got.Retro != "retro text" {
			t.Errorf("milestone = %+v, %v; want report, rounds and retro", got, err)
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetMilestoneRetro(ctx, "nope-m1", "x")
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("retro of an unknown milestone err = %v; want ErrNotFound", err)
		}
	})
	t.Run("MS-4_task_milestone_and_MS-12_size", func(t *testing.T) {
		s, _ := newStore(t)
		createMilestone(t, s, project, "search")
		createTasks(t, s, "t1", "t2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskMilestone(ctx, "t1", msOne); err != nil {
				return err
			}
			return tx.SetTaskSize(ctx, "t1", model.SizeL)
		})
		tasks, err := s.MilestoneTasks(ctx, msOne)
		if err != nil || len(tasks) != 1 || tasks[0].ID != "t1" || tasks[0].Size != model.SizeL {
			t.Errorf("MilestoneTasks = %+v, %v; want t1 of size L", tasks, err)
		}
		for name, fn := range map[string]func(ctx context.Context, tx *Tx) error{
			"unknown size": func(ctx context.Context, tx *Tx) error { return tx.SetTaskSize(ctx, "t2", "XL") },
			"create with XL": func(ctx context.Context, tx *Tx) error {
				return tx.CreateTask(ctx, model.Task{ID: "t3", Project: project, Title: "x", Shape: model.ShapePR, Size: "XL"})
			},
			"unknown task":            func(ctx context.Context, tx *Tx) error { return tx.SetTaskMilestone(ctx, "t9", msOne) },
			"size of an unknown task": func(ctx context.Context, tx *Tx) error { return tx.SetTaskSize(ctx, "t9", model.SizeS) },
		} {
			if err := s.Transition(ctx, fn); !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrNotFound) {
				t.Errorf("%s: err = %v; want ErrInvalid or ErrNotFound", name, err)
			}
		}
	})
}
