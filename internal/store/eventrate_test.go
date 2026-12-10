package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

func appendProgress(t *testing.T, s *Store, id model.TaskID, n int) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for range n {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: id, Detail: "x"}); err != nil {
				return err
			}
		}
		return nil
	})
}

// TestEventRatesOB25: see SCENARIOS OB-25. EventRates counts the events at or after since per type, and
// TopEventSource names the task with most events of a type.
func TestEventRatesOB25(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	createTasks(t, s, "t1", "t2")
	appendProgress(t, s, "t1", 4) // old
	clk.Advance(time.Hour)
	since := clk.Now()
	appendProgress(t, s, "t1", 2)
	appendProgress(t, s, "t2", 5)
	got, err := s.EventRates(ctx, since)
	if err != nil {
		t.Fatalf("EventRates: %v", err)
	}
	want := []EventRate{{Type: model.EventProgress, Count: 7}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("EventRates (-want +got):\n%s", diff)
	}
	top, err := s.TopEventSource(ctx, model.EventProgress, since)
	if err != nil {
		t.Fatalf("TopEventSource: %v", err)
	}
	if top.TaskID != "t2" || top.Project != project || top.Count != 5 {
		t.Errorf("top = %+v; want t2 with 5", top)
	}
	all, err := s.EventRates(ctx, time.Time{})
	if err != nil {
		t.Fatalf("EventRates(zero): %v", err)
	}
	if len(all) == 0 {
		t.Fatal("EventRates(zero) is empty; want every type")
	}
}

// TestRecordEventRateExceededOB25: see SCENARIOS OB-25. The event has no project and its detail is kept.
func TestRecordEventRateExceededOB25(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	if err := s.RecordEventRateExceeded(ctx, "queue_waiting: 5000 in 10m"); err != nil {
		t.Fatalf("RecordEventRateExceeded: %v", err)
	}
	evs, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Type != model.EventRateExceeded || evs[0].Project != "" || evs[0].Detail != "queue_waiting: 5000 in 10m" {
		t.Errorf("events = %+v; want one event_rate_exceeded", evs)
	}
}

// TestEventRatesEmptyOB25: see SCENARIOS OB-25. An empty log has no rates and no top source.
func TestEventRatesEmptyOB25(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	got, err := s.EventRates(ctx, clk.Now())
	if err != nil || len(got) != 0 {
		t.Fatalf("EventRates = %v, %v; want none", got, err)
	}
	if _, err := s.TopEventSource(ctx, model.EventProgress, clk.Now()); !errors.Is(err, ErrNotFound) {
		t.Errorf("TopEventSource = %v; want ErrNotFound", err)
	}
}

// TestEventRatesBeyondNewestOB25: see SCENARIOS OB-25. A window that starts after the newest event counts nothing.
func TestEventRatesBeyondNewestOB25(t *testing.T) {
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	appendProgress(t, s, "t1", 3)
	got, err := s.EventRates(context.Background(), clk.Now().Add(time.Hour))
	if err != nil || len(got) != 0 {
		t.Fatalf("EventRates = %v, %v; want none", got, err)
	}
}

// TestEventRatesClosedStoreOB25: see SCENARIOS OB-25. A store that cannot be read is an error, never an empty count.
func TestEventRatesClosedStoreOB25(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EventRates(ctx, clk.Now()); err == nil {
		t.Error("EventRates on a closed store = nil error")
	}
	if _, err := s.TopEventSource(ctx, model.EventProgress, clk.Now()); err == nil {
		t.Error("TopEventSource on a closed store = nil error")
	}
	if err := s.RecordEventRateExceeded(ctx, "x"); err == nil {
		t.Error("RecordEventRateExceeded on a closed store = nil error")
	}
}
