package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// UI-R08: the events of one task after a cursor, in order, capped by the limit.
func TestUIR08TaskEventsAfter(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	createTasks(t, s, "one", "two")
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		for _, task := range []model.TaskID{"two", "one", "one"} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: task}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	all, err := s.TaskEventsAfter(ctx, "one", 0, 10)
	if err != nil || len(all) != 3 {
		t.Fatalf("TaskEventsAfter(one, 0) = %d events, %v; want 3 (task_created and two progress)", len(all), err)
	}
	for _, ev := range all {
		if ev.TaskID != "one" {
			t.Errorf("event %d belongs to %q, want one", ev.Seq, ev.TaskID)
		}
	}
	rest, err := s.TaskEventsAfter(ctx, "one", all[0].Seq, 1)
	if err != nil || len(rest) != 1 || rest[0].Seq != all[1].Seq {
		t.Errorf("TaskEventsAfter(one, %d, 1) = %v, %v; want only event %d", all[0].Seq, rest, err, all[1].Seq)
	}
}

// UI-R08: one read gives the runs and the nudge counts of many tasks.
func TestUIR08BatchReads(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	createTasks(t, s, "one", "two", "three")
	const fix = "nudge-fix"
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		for _, r := range []model.Run{
			{ID: "r1", TaskID: "one", Number: 1, State: model.RunStarting},
			{ID: "r2", TaskID: "one", Number: 2, State: model.RunStarting},
			{ID: "r3", TaskID: "two", Number: 1, State: model.RunStarting},
		} {
			if err := tx.CreateRun(ctx, r); err != nil {
				return err
			}
		}
		for _, run := range []struct {
			task model.TaskID
			id   model.RunID
		}{{"one", "r1"}, {"one", "r1"}, {"two", "r3"}, {"three", "r9"}} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: project,
				TaskID: run.task, RunID: run.id, Detail: fix}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	runs, err := s.RunsOf(ctx, []model.TaskID{"one", "two", "three"})
	if err != nil {
		t.Fatalf("RunsOf: %v", err)
	}
	if len(runs["one"]) != 2 || runs["one"][0].Number != 1 || runs["one"][1].Number != 2 || len(runs["two"]) != 1 || len(runs["three"]) != 0 {
		t.Errorf("RunsOf = %v; want two runs of one by number, one of two, none of three", runs)
	}
	nudges, err := s.NudgeCountsOf(ctx, []model.TaskID{"one", "two"})
	if err != nil {
		t.Fatalf("NudgeCountsOf: %v", err)
	}
	want := map[model.RunID]map[string]int{"r1": {fix: 2}, "r3": {fix: 1}}
	if diff := cmp.Diff(want, nudges); diff != "" {
		t.Errorf("NudgeCountsOf mismatch (-want +got):\n%s", diff)
	}
	if got, err := s.RunsOf(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("RunsOf(nil) = %v, %v; want an empty answer", got, err)
	}
}
