package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// learnTask creates task id labelled learn in state.
func learnTask(t *testing.T, s *Store, id model.TaskID, state model.TaskState) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: id, Project: project, Title: "learn", Shape: model.ShapePR,
			State: state, Labels: []string{model.LabelLearn}})
	})
}

// TestLR29LearnReadsSkipLearnTasks: learn tasks count in no learn read (SCENARIOS LR-29).
func TestLR29LearnReadsSkipLearnTasks(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	learnTask(t, s, "l1", model.TaskDone)
	createTasks(t, s, "a1")
	clk.Advance(time.Minute)
	learnRed(t, s, "l1", 1, model.RedLint, "x")
	learnRed(t, s, "a1", 2, model.RedLint, "y")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, id := range []model.TaskID{"l1", "a1"} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerIntervened, Project: project, TaskID: id,
				Attrs: model.Attrs{model.AttrKind: model.InterventionHoldAdd}}); err != nil {
				return err
			}
		}
		return nil
	})
	from, to := t0, clk.Now()
	ivs, err := s.LearnInterventions(ctx, project, from, to)
	if err != nil || len(ivs) != 1 || ivs[0].TaskID != "a1" {
		t.Errorf("LearnInterventions = %+v, %v; want a1 only", ivs, err)
	}
	hold := model.RedCause(model.InterventionHoldAdd)
	if n, err := s.CauseCount(ctx, project, hold, from, to); err != nil || n != 1 {
		t.Errorf("CauseCount of %s = %d, %v; want 1", hold, n, err)
	}
	reds, err := s.LearnReds(ctx, project, from, to)
	if err != nil || len(reds) != 1 || reds[0].TaskID != "a1" {
		t.Errorf("LearnReds = %+v, %v; want a1 only", reds, err)
	}
	ev, err := s.RedEvidence(ctx, project, model.RedLint, from, to, 5)
	if err != nil || len(ev) != 1 || ev[0].TaskID != "a1" {
		t.Errorf("RedEvidence = %+v, %v; want a1 only", ev, err)
	}
	if n, err := s.CauseCount(ctx, project, model.RedLint, from, to); err != nil || n != 1 {
		t.Errorf("CauseCount = %d, %v; want 1", n, err)
	}
}

// TestLR26LearnLoad: open learn tasks are those not ended, the week those created in it (SCENARIOS LR-26).
func TestLR26LearnLoad(t *testing.T) {
	s, clk := newStore(t)
	learnTask(t, s, "d1", model.TaskDone)
	learnTask(t, s, "f1", model.TaskFailed)
	clk.Advance(8 * 24 * time.Hour)
	learnTask(t, s, "open", model.TaskQueued)
	createTasks(t, s, "ordinary")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		got, err := tx.LearnLoad(ctx, project, tx.Now().Add(-7*24*time.Hour))
		if diff := cmp.Diff(LearnLoad{Open: 1, Created: 1}, got); diff != "" {
			t.Errorf("LearnLoad (-want +got):\n%s", diff)
		}
		return err
	})
}

// TestLR28LearnEnds: the newest ended fix and follow-up tasks, newest first (SCENARIOS LR-28).
func TestLR28LearnEnds(t *testing.T) {
	s, clk := newStore(t)
	for _, c := range []struct {
		id    model.TaskID
		kind  model.LearnKind
		state model.TaskState
	}{
		{"a", model.LearnFix, model.TaskFailed},
		{"b", model.LearnFollowUp, model.TaskCanceled},
		{"c", model.LearnRevert, model.TaskFailed},
		{"d", model.LearnFix, model.TaskQueued},
	} {
		learnTask(t, s, c.id, c.state)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateLearn(ctx, model.LearnTask{TaskID: c.id, Project: project, Cause: model.RedLint,
				Window: time.Hour, Kind: c.kind})
		})
		clk.Advance(time.Minute)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		got, err := tx.LearnEnds(ctx, project, 2)
		want := []LearnEnd{{TaskID: "b", State: model.TaskCanceled, At: t0.Add(time.Minute)},
			{TaskID: "a", State: model.TaskFailed, At: t0}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("LearnEnds (-want +got):\n%s", diff)
		}
		return err
	})
}
