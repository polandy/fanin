package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

var errRollback = errors.New("rollback on purpose")

func TestChangedClosesAfterCommitOnly(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	ch := s.Changed()
	if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task("t1")); err != nil {
			return err
		}
		return errRollback
	}); err == nil {
		t.Fatal("Transition: want the rollback error, got nil")
	}
	select {
	case <-ch:
		t.Fatal("Changed fired for a rolled-back transaction")
	default:
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
	<-ch
}

func TestEventsAfterReturnsOnlyNewerInOrder(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
	first, err := s.EventsAfter(ctx, 0, 10)
	if err != nil || len(first) != 1 {
		t.Fatalf("EventsAfter(0) = %v, %v; want one event", first, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t2")) })
	got, err := s.EventsAfter(ctx, first[0].Seq, 10)
	if err != nil {
		t.Fatalf("EventsAfter: %v", err)
	}
	if len(got) != 1 || got[0].TaskID != "t2" || got[0].Seq <= first[0].Seq {
		t.Errorf("EventsAfter(%d) = %+v; want only the t2 event", first[0].Seq, got)
	}
	limited, err := s.EventsAfter(ctx, 0, 1)
	if err != nil || len(limited) != 1 {
		t.Errorf("EventsAfter(0, 1) = %v, %v; want one event", limited, err)
	}
}

func TestAllHoldsSpansProjectsAndSkipsLifted(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	a := setHold(t, s, model.Hold{Project: "a", Kind: model.HoldMerge, Reason: "r"})
	setHold(t, s, model.Hold{Project: "b", Kind: model.HoldMerge, Reason: "r"})
	liftHold(t, s, a)
	got, err := s.AllHolds(ctx)
	if err != nil {
		t.Fatalf("AllHolds: %v", err)
	}
	var projects []string
	for _, h := range got {
		projects = append(projects, h.Project)
	}
	if diff := cmp.Diff([]string{"b"}, projects); diff != "" {
		t.Errorf("AllHolds projects (-want +got):\n%s", diff)
	}
}

func TestLastEventSeqTracksTheNewestEvent(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if got, err := s.LastEventSeq(ctx); err != nil || got != 0 {
		t.Fatalf("LastEventSeq on an empty log = %d, %v; want 0", got, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
	evs, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("EventsAfter: %v", err)
	}
	if got, err := s.LastEventSeq(ctx); err != nil || got != evs[len(evs)-1].Seq {
		t.Errorf("LastEventSeq = %d, %v; want %d", got, err, evs[len(evs)-1].Seq)
	}
}

func TestProjectReads(t *testing.T) {
	s, _ := newStore(t)
	other := task("other")
	other.Project = projectB
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, tk := range []model.Task{task("a1"), task("a2"), other} {
			if err := tx.CreateTask(ctx, tk); err != nil {
				return err
			}
		}
		for _, id := range []model.TaskID{"a1", "other"} {
			if _, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: id, Question: "q " + string(id),
				Options: []model.Option{{Label: "x"}, {Label: "y"}}}); err != nil {
				return err
			}
		}
		return nil
	})
	ctx := context.Background()
	tasks, err := s.ProjectTasks(ctx, project)
	if err != nil || len(tasks) != 2 || tasks[0].ID != "a1" || tasks[1].ID != "a2" {
		t.Fatalf("ProjectTasks = %v, %v; want a1, a2", tasks, err)
	}
	qs, err := s.ProjectQuestions(ctx, project)
	if err != nil || len(qs) != 1 || qs[0].TaskID != "a1" {
		t.Fatalf("ProjectQuestions = %v, %v; want one for a1", qs, err)
	}
	projects, err := s.Projects(ctx)
	if err != nil || len(projects) != 2 || projects[0] != project || projects[1] != projectB {
		t.Fatalf("Projects = %v, %v; want proj-a, proj-b", projects, err)
	}
}

// see SCENARIOS WD-13
func TestLastEventAtIsTheProjectsNewestEvent(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	if _, ok, err := s.LastEventAt(ctx, project); err != nil || ok {
		t.Fatalf("LastEventAt on an empty log = ok %v, %v; want none", ok, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
	clk.Advance(time.Hour)
	other := task("t2")
	other.Project = projectB
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, other) })
	got, ok, err := s.LastEventAt(ctx, project)
	if err != nil || !ok || !got.Equal(t0) {
		t.Errorf("LastEventAt = %v, %v, %v; want %v from the project's own event", got, ok, err, t0)
	}
}
