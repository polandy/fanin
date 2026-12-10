package dbsize

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

const mib = 1 << 20

var errRead = errors.New("read failed")

type fakeSource struct {
	file, wal int64
	err       error
	mu        sync.Mutex
	calls     int
}

func (f *fakeSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeSource) Size(context.Context) (store.Size, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.err != nil {
		return store.Size{}, f.err
	}
	return store.Size{PageSize: 1, PageCount: f.file, WALBytes: f.wal, Rows: map[string]int64{"events": 7}}, nil
}

type recorder struct{ notes []notify.Note }

func (r *recorder) Notify(_ context.Context, n notify.Note) error {
	r.notes = append(r.notes, n)
	return nil
}

var start = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

func rig() (*Watcher, *fakeSource, *recorder, *clock.Manual) {
	src := &fakeSource{file: 10 * mib}
	rec := &recorder{}
	clk := clock.NewManual(start)
	w := New(src, rec, clk, config.StoreBudget{SizeMB: 500, WALMB: 64, GrowthPerDayMB: 50}, nil)
	return w, src, rec, clk
}

func sample(t *testing.T, w *Watcher) {
	t.Helper()
	if err := w.Sample(context.Background()); err != nil {
		t.Fatalf("Sample: %v", err)
	}
}

// TestSizeBudgetAlarmOB28 see SCENARIOS OB-28: a crossed budget raises one notice, none while it holds within a day,
// one more when it crossed again after falling back, and one a day later while it still holds.
func TestSizeBudgetAlarmOB28(t *testing.T) {
	w, src, rec, clk := rig()
	w.cfg.GrowthPerDayMB = 1 << 20 // the jumps below are the size budget's test, not the growth's
	src.file = 600 * mib
	sample(t, w)
	if len(rec.notes) != 1 || !strings.Contains(rec.notes[0].Text, "600") {
		t.Fatalf("notes = %+v, want one naming the size", rec.notes)
	}
	if got := w.Problems(); len(got) != 1 || !strings.Contains(got[0], "500") {
		t.Errorf("Problems = %v, want one naming the budget", got)
	}
	calls := src.calls
	clk.Advance(time.Hour)
	sample(t, w)
	if src.calls != calls+1 || len(rec.notes) != 1 {
		t.Errorf("after an hour: %d samples, %d notes; want one more sample and still one note", src.calls-calls, len(rec.notes))
	}
	src.file = 100 * mib
	clk.Advance(time.Minute)
	sample(t, w)
	if got := w.Problems(); len(got) != 0 {
		t.Errorf("Problems = %v, want none back under", got)
	}
	src.file = 700 * mib
	clk.Advance(time.Minute)
	sample(t, w)
	if len(rec.notes) != 2 {
		t.Fatalf("notes = %d, want one more after crossing again", len(rec.notes))
	}
	clk.Advance(25 * time.Hour)
	sample(t, w)
	if len(rec.notes) != 3 {
		t.Errorf("notes = %d, want a repeat after a day", len(rec.notes))
	}
}

// TestWALBudgetOB28 see SCENARIOS OB-28: the WAL has its own budget.
func TestWALBudgetOB28(t *testing.T) {
	w, src, rec, _ := rig()
	w.cfg.GrowthPerDayMB = 1 << 20
	src.wal = 400 * mib
	sample(t, w)
	if len(rec.notes) != 1 || !strings.Contains(rec.notes[0].Text, "WAL") {
		t.Errorf("notes = %+v, want one about the WAL", rec.notes)
	}
}

// TestGrowthBudgetOB28 see SCENARIOS OB-28: growth is extrapolated to a day from the samples kept.
func TestGrowthBudgetOB28(t *testing.T) {
	w, src, rec, clk := rig()
	sample(t, w)
	src.file = 12 * mib
	clk.Advance(time.Minute)
	sample(t, w)
	if len(rec.notes) != 0 {
		t.Fatalf("notes = %+v, want none from a span too short to judge", rec.notes)
	}
	src.file = 30 * mib
	clk.Advance(time.Hour)
	sample(t, w)
	if len(rec.notes) != 1 || !strings.Contains(rec.notes[0].Text, "growth") {
		t.Errorf("notes = %+v, want one about growth", rec.notes)
	}
}

// TestSizeFailureOB29 see SCENARIOS OB-29: an unreadable size is logged, degrades health, and the next tick tries again.
func TestSizeFailureOB29(t *testing.T) {
	w, src, rec, clk := rig()
	src.err = errRead
	if err := w.Sample(context.Background()); !errors.Is(err, errRead) {
		t.Fatalf("Sample = %v, want the read error", err)
	}
	if got := w.Problems(); len(got) != 1 || !strings.Contains(got[0], "unreadable") {
		t.Errorf("Problems = %v, want one saying the size is unreadable", got)
	}
	if len(rec.notes) != 0 {
		t.Errorf("notes = %+v, want none for an unreadable size", rec.notes)
	}
	src.err = nil
	clk.Advance(time.Minute)
	sample(t, w)
	if got := w.Problems(); len(got) != 0 {
		t.Errorf("Problems = %v, want none once the size reads again", got)
	}
}

// TestRunSurvivesFailureOB29 see SCENARIOS OB-29: Run keeps sampling after a failed read and stops with its context.
func TestRunSurvivesFailureOB29(t *testing.T) {
	w, src, _, clk := rig()
	src.err = errRead
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	for clk.Pending() == 0 {
		runtime.Gosched()
	}
	clk.Advance(Interval)
	for src.callCount() < 2 {
		runtime.Gosched()
	}
	cancel()
	<-done
	if src.callCount() < 2 {
		t.Errorf("samples = %d, want Run to try again after a failure", src.calls)
	}
}

// TestLastOB28 see SCENARIOS OB-28: the last reading feeds the metrics.
func TestLastOB28(t *testing.T) {
	w, _, _, _ := rig()
	if _, ok := w.Last(); ok {
		t.Error("Last before a sample = ok, want none")
	}
	sample(t, w)
	if got, ok := w.Last(); !ok || got.Rows["events"] != 7 {
		t.Errorf("Last = %+v, %v; want the sampled size", got, ok)
	}
}
