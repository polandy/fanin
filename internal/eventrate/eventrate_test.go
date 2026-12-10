package eventrate

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

var errRead = errors.New("read failed")

// fakeSource answers the counts the test sets and counts its evaluations, so an absence assertion can fail.
type fakeSource struct {
	counts      map[model.EventType]int
	evaluations int
	since       []time.Time
	recorded    []string
	err         error
}

func (f *fakeSource) EventRates(_ context.Context, since time.Time) ([]store.EventRate, error) {
	f.evaluations++
	f.since = append(f.since, since)
	if f.err != nil {
		return nil, f.err
	}
	var out []store.EventRate
	for typ, n := range f.counts {
		out = append(out, store.EventRate{Type: typ, Count: n})
	}
	return out, nil
}

func (f *fakeSource) TopEventSource(context.Context, model.EventType, time.Time) (store.EventTop, error) {
	return store.EventTop{Project: "alpha", TaskID: "t-runaway", Count: 900}, nil
}

func (f *fakeSource) RecordEventRateExceeded(_ context.Context, detail string) error {
	f.recorded = append(f.recorded, detail)
	return nil
}

type recorder struct{ notes []notify.Note }

func (r *recorder) Notify(_ context.Context, n notify.Note) error {
	r.notes = append(r.notes, n)
	return nil
}

var start = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

func rig(threshold int) (*Watcher, *fakeSource, *recorder, *clock.Manual) {
	src := &fakeSource{counts: map[model.EventType]int{}}
	rec := &recorder{}
	clk := clock.NewManual(start)
	w := New(src, rec, clk, config.EventRate{MaxPerType: threshold, Window: config.Duration(10 * time.Minute)}, nil)
	return w, src, rec, clk
}

func eval(t *testing.T, w *Watcher) {
	t.Helper()
	if err := w.Evaluate(context.Background()); err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
}

// TestBurstOneNoticeOB25: see SCENARIOS OB-25. A type over the threshold raises one notice naming type, count and
// top task, and one event_rate_exceeded; a sustained burst stays one.
func TestBurstOneNoticeOB25(t *testing.T) {
	w, src, rec, clk := rig(1000)
	src.counts[model.EventQueueWaiting] = 5000
	eval(t, w)
	for range 3 {
		clk.Advance(time.Minute)
		src.counts[model.EventQueueWaiting] += 6000
		eval(t, w)
	}
	if len(rec.notes) != 1 || len(src.recorded) != 1 {
		t.Fatalf("notes = %d, events = %d; want 1 and 1", len(rec.notes), len(src.recorded))
	}
	n := rec.notes[0]
	for _, want := range []string{"queue_waiting", "5000", "10m0s", "alpha", "t-runaway"} {
		if !strings.Contains(n.Text, want) {
			t.Errorf("note %q lacks %q", n.Text, want)
		}
	}
	if n.Key == "" || n.Priority != notify.PriorityHigh {
		t.Errorf("note key %q priority %v; want a key and high priority", n.Key, n.Priority)
	}
	if want := start.Add(-10 * time.Minute); !src.since[0].Equal(want) {
		t.Errorf("window start = %v; want %v", src.since[0], want)
	}
}

// TestRearmOB25: see SCENARIOS OB-25. Falling back to the threshold re-arms the alarm; the next burst notices again.
func TestRearmOB25(t *testing.T) {
	w, src, rec, _ := rig(1000)
	src.counts[model.EventQueueWaiting] = 2000
	eval(t, w)
	src.counts[model.EventQueueWaiting] = 1000 // at the threshold is not over it
	eval(t, w)
	if len(rec.notes) != 1 {
		t.Fatalf("notes = %d after the fall; want 1", len(rec.notes))
	}
	src.counts[model.EventQueueWaiting] = 1500
	eval(t, w)
	if len(rec.notes) != 2 || len(src.recorded) != 2 {
		t.Fatalf("notes = %d, events = %d after the second burst; want 2 and 2", len(rec.notes), len(src.recorded))
	}
}

// TestTypesIndependentOB25: see SCENARIOS OB-25. Each type has its own alarm.
func TestTypesIndependentOB25(t *testing.T) {
	w, src, rec, _ := rig(10)
	src.counts[model.EventQueueWaiting] = 50
	eval(t, w)
	src.counts[model.EventProgress] = 50
	eval(t, w)
	if len(rec.notes) != 2 {
		t.Fatalf("notes = %d; want one per type", len(rec.notes))
	}
}

// TestUnderThresholdOB25: see SCENARIOS OB-25. Under the threshold nothing is noticed; the evaluation counter proves
// the watcher looked.
func TestUnderThresholdOB25(t *testing.T) {
	w, src, rec, clk := rig(1000)
	src.counts[model.EventQueueWaiting] = 999
	for range 5 {
		clk.Advance(time.Minute)
		eval(t, w)
	}
	if src.evaluations != 5 {
		t.Fatalf("evaluations = %d; want 5", src.evaluations)
	}
	if len(rec.notes) != 0 || len(src.recorded) != 0 {
		t.Errorf("notes = %d, events = %d; want none", len(rec.notes), len(src.recorded))
	}
}

// TestReadErrorOB25: see SCENARIOS OB-25. An unreadable count is an error, never a verdict.
func TestReadErrorOB25(t *testing.T) {
	w, src, rec, _ := rig(1)
	src.err = errRead
	err := w.Evaluate(context.Background())
	if !errors.Is(err, errRead) {
		t.Fatalf("Evaluate = %v; want errRead", err)
	}
	if len(rec.notes) != 0 {
		t.Errorf("notes = %d; want none", len(rec.notes))
	}
}
