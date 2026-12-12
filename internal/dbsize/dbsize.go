// Package dbsize samples the database size once a minute and raises one owner notice when the file, the WAL or the
// growth per day passes its budget (SCENARIOS OB-28, OB-29).
package dbsize

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// Interval is how often Run samples.
const Interval = time.Minute

const (
	// RepeatAfter is how long a budget that still holds waits before it is noticed again.
	RepeatAfter = 24 * time.Hour
	// minGrowthSpan is the shortest span of samples the growth per day is extrapolated from.
	minGrowthSpan = 10 * time.Minute
	day           = 24 * time.Hour
	// NoteState is the dedup state of a notice; the instant makes each repeat a new one.
	NoteState = "over-budget"
)

// Budget kinds name the three budgets.
const (
	kindSize   = "size"
	kindWAL    = "wal"
	kindGrowth = "growth"
	kindRead   = "read"
)

// Source is the part of the store a Watcher reads.
type Source interface {
	Size(ctx context.Context) (store.Size, error)
}

type point struct {
	at    time.Time
	bytes int64
}

type alarm struct {
	problem string
	last    time.Time
}

// Watcher samples the size and alarms on the budgets it passes. Only one goroutine calls Sample; Problems and Last
// may be called from any.
type Watcher struct {
	src   Source
	out   notify.Notifier
	clock clock.Clock
	cfg   config.StoreBudget
	log   *slog.Logger

	mu      sync.Mutex
	last    store.Size
	hasLast bool
	active  map[string]*alarm
	history []point
}

// New returns a Watcher; log may be nil.
func New(src Source, out notify.Notifier, clk clock.Clock, cfg config.StoreBudget, log *slog.Logger) *Watcher {
	if log == nil {
		log = slog.Default()
	}
	return &Watcher{src: src, out: out, clock: clk, cfg: cfg, log: log, active: map[string]*alarm{}}
}

// Run samples every Interval until ctx ends; a failed sample is logged and tried again at the next tick.
func (w *Watcher) Run(ctx context.Context) {
	for {
		if err := w.Sample(ctx); err != nil && ctx.Err() == nil {
			w.log.ErrorContext(ctx, "dbsize: sample failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.clock.After(Interval):
		}
	}
}

// Last is the newest size read; ok is false before the first one.
func (w *Watcher) Last() (store.Size, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last, w.hasLast
}

// Problems lists the budgets that are passed now, and an unreadable size, for the health answer.
func (w *Watcher) Problems() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, k := range []string{kindRead, kindSize, kindWAL, kindGrowth} {
		if a := w.active[k]; a != nil {
			out = append(out, a.problem)
		}
	}
	return out
}

// Sample reads the size and judges the budgets. An unreadable size degrades health and is returned; it raises no
// notice, as it says nothing about the budgets.
func (w *Watcher) Sample(ctx context.Context) error {
	size, err := w.src.Size(ctx)
	now := w.clock.Now()
	if err != nil {
		w.mu.Lock()
		w.active[kindRead] = &alarm{problem: fmt.Sprintf("database size unreadable: %v", err)}
		w.mu.Unlock()
		return fmt.Errorf("dbsize: read the database size: %w", err)
	}
	total := size.FileBytes() + size.WALBytes
	over := map[string]string{}
	if b := w.cfg.SizeBytes(); size.FileBytes() > b {
		over[kindSize] = fmt.Sprintf("database file %s is over the %s budget (store_budget.size_mb)", human(size.FileBytes()), human(b))
	}
	if b := w.cfg.WALBytes(); size.WALBytes > b {
		over[kindWAL] = fmt.Sprintf("database WAL %s is over the %s budget (store_budget.wal_mb)", human(size.WALBytes), human(b))
	}
	w.mu.Lock()
	rate, ok := w.growthPerDay(now, total)
	if b := w.cfg.GrowthPerDayBytes(); ok && rate > b {
		over[kindGrowth] = fmt.Sprintf("database growth %s per day is over the %s budget (store_budget.growth_per_day_mb)", human(rate), human(b))
	}
	w.last, w.hasLast = size, true
	delete(w.active, kindRead)
	var due []string
	for _, k := range []string{kindSize, kindWAL, kindGrowth} {
		text, isOver := over[k]
		a := w.active[k]
		switch {
		case !isOver:
			delete(w.active, k)
		case a == nil:
			w.active[k] = &alarm{problem: text, last: now}
			due = append(due, k)
		default:
			a.problem = text
			if now.Sub(a.last) >= RepeatAfter {
				a.last = now
				due = append(due, k)
			}
		}
	}
	w.mu.Unlock()
	for _, k := range due {
		w.notify(ctx, k, over[k], now)
	}
	return nil
}

// growthPerDay extrapolates the growth since the oldest sample of the last day to a day; ok is false while the
// samples span less than minGrowthSpan. The caller holds mu.
func (w *Watcher) growthPerDay(now time.Time, total int64) (int64, bool) {
	w.history = append(w.history, point{at: now, bytes: total})
	cut := 0
	for i, p := range w.history {
		if now.Sub(p.at) > day {
			cut = i
		}
	}
	w.history = w.history[cut:]
	old := w.history[0]
	span := now.Sub(old.at)
	if span < minGrowthSpan {
		return 0, false
	}
	return int64(float64(total-old.bytes) * float64(day) / float64(span)), true
}

func (w *Watcher) notify(ctx context.Context, kind, text string, now time.Time) {
	note := notify.Note{Text: text + "; see docs/user/operation.md, Database size", Priority: notify.PriorityHigh,
		Key: "db-size/" + kind, State: NoteState + "@" + now.Format(time.RFC3339)}
	if err := w.out.Notify(ctx, note); err != nil {
		w.log.ErrorContext(ctx, "dbsize: notice failed", "budget", kind, "err", err)
	}
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}
