package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// Size of the per-step read benchmark's event log.
const (
	benchTasks         = 200
	benchEventsPerTask = 50
)

// benchEventStore opens a store with benchTasks tasks over two projects, each with one run and
// benchEventsPerTask events of a few types.
func benchEventStore(b *testing.B) (*Store, []model.TaskID) {
	b.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "fanin.db"), clock.NewManual(t0))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() {
		if err := s.Close(); err != nil {
			b.Errorf("Close: %v", err)
		}
	})
	types := []model.EventType{model.EventWorkerNudged, model.EventGateVerdict, model.EventHookStarted}
	ids := make([]model.TaskID, 0, benchTasks)
	for i := range benchTasks {
		id := model.TaskID(fmt.Sprintf("bench-%03d", i))
		ids = append(ids, id)
		proj := []string{project, projectB}[i%2]
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: "t", Shape: model.ShapePR}); err != nil {
				return err
			}
			run := model.RunID(string(id) + "-run-1")
			if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Slot: i + 1, State: model.RunWorking}); err != nil {
				return err
			}
			for j := range benchEventsPerTask {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: types[j%len(types)], Project: proj, TaskID: id,
					RunID: run, Detail: "d"}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			b.Fatalf("seed task %s: %v", id, err)
		}
	}
	return s, ids
}

// BenchmarkPerStepEventReads times each event read the scheduler makes per step (SCENARIOS SQ-21).
func BenchmarkPerStepEventReads(b *testing.B) {
	ctx := context.Background()
	s, ids := benchEventStore(b)
	open := ids[benchTasks-20:]
	last, err := s.LastEventSeq(ctx)
	if err != nil {
		b.Fatal(err)
	}
	reads := []struct {
		name string
		read func(id model.TaskID) error
	}{
		{"Events", func(id model.TaskID) error { _, err := s.Events(ctx, id); return err }},
		{"LastTaskEvent", func(id model.TaskID) error {
			_, err := s.LastTaskEvent(ctx, id, model.EventGateVerdict)
			return err
		}},
		{"TaskEventsOfType", func(id model.TaskID) error {
			_, err := s.TaskEventsOfType(ctx, id, model.EventHookStarted)
			return err
		}},
		{"LatestEventsOf", func(model.TaskID) error {
			_, err := s.LatestEventsOf(ctx, model.EventGateVerdict, open)
			return err
		}},
		{"LastEventSeq", func(model.TaskID) error { _, err := s.LastEventSeq(ctx); return err }},
		{"EventsAfter", func(model.TaskID) error { _, err := s.EventsAfter(ctx, last-100, 100); return err }},
		{"LastEventAt", func(model.TaskID) error { _, _, err := s.LastEventAt(ctx, project); return err }},
		{"LatestEvents", func(model.TaskID) error { _, err := s.LatestEvents(ctx); return err }},
		{"LastProjectEvent", func(model.TaskID) error {
			_, err := s.LastProjectEvent(ctx, project, model.EventGateVerdict)
			return err
		}},
	}
	for _, r := range reads {
		b.Run(r.name, func(b *testing.B) {
			for i := range b.N {
				if err := r.read(ids[i%benchTasks]); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
