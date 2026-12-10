package metrics

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Bucket upper bounds of the timing histograms, in seconds (fix rounds in rounds).
var (
	// CIWaitBuckets are the buckets of fanin_gate_ci_wait_seconds.
	CIWaitBuckets = []float64{60, 300, 900, 1800, 3600, 7200, 14400, 28800}
	// ReviewBuckets are the buckets of fanin_review_seconds.
	ReviewBuckets = []float64{60, 120, 300, 600, 900, 1800, 3600}
	// FixRoundBuckets are the buckets of fanin_gate_fix_rounds.
	FixRoundBuckets = []float64{0, 1, 2, 3, 5, 8}
	// TimeToMergeBuckets are the buckets of fanin_time_to_merge_seconds.
	TimeToMergeBuckets = []float64{1800, 3600, 7200, 14400, 28800, 86400, 259200, 604800}
	// TaskStateBuckets are the buckets of fanin_task_state_seconds.
	TaskStateBuckets = []float64{60, 300, 900, 1800, 3600, 7200, 14400, 28800, 86400}
	// LoopStepBuckets are the buckets of fanin_loop_step_seconds.
	LoopStepBuckets = []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30}
	// StoreWaitBuckets are the buckets of fanin_store_wait_seconds.
	StoreWaitBuckets = []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5}
)

// Histogram counts observations into fixed buckets; it is safe for concurrent use.
type Histogram struct {
	mu      sync.Mutex
	buckets []float64
	counts  []int64
	sum     float64
	n       int64
}

// NewHistogram returns an empty histogram with the upper bounds buckets, ascending.
func NewHistogram(buckets []float64) *Histogram {
	return &Histogram{buckets: buckets, counts: make([]int64, len(buckets))}
}

// Observe adds v.
func (h *Histogram) Observe(v float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, le := range h.buckets {
		if v <= le {
			h.counts[i]++
		}
	}
	h.sum += v
	h.n++
}

// write renders the series of h with labels, which end in a comma when set.
func (h *Histogram) write(w *bytes.Buffer, name, labels string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	writeSeries(w, name, labels, h.buckets, h.counts, h.sum, h.n)
}

// writeSeries renders one histogram series from its cumulative bucket counts.
func writeSeries(w *bytes.Buffer, name, labels string, buckets []float64, counts []int64, sum float64, n int64) {
	for i, le := range buckets {
		fmt.Fprintf(w, "%s_bucket{%sle=%q} %d\n", name, labels, strconv.FormatFloat(le, 'g', -1, 64), counts[i])
	}
	suffix := ""
	if labels != "" {
		suffix = "{" + labels[:len(labels)-1] + "}"
	}
	fmt.Fprintf(w, "%s_bucket{%sle=\"+Inf\"} %d\n%s_sum%s %s\n%s_count%s %d\n", name, labels, n,
		name, suffix, strconv.FormatFloat(sum, 'g', -1, 64), name, suffix, n)
}

// Timings holds the duration histograms and the store row counts the process observes on its clock. They restart
// at 0 with the daemon; every method takes a nil receiver, so a daemon without timings passes none.
type Timings struct {
	ciWait, review, fixRounds, toMerge, loopStep, storeWait *Histogram
	states                                                  map[model.TaskState]*Histogram
	mu                                                      sync.Mutex
	rows                                                    map[string]int64
	rowErrors                                               atomic.Int64
}

// NewTimings returns empty timings.
func NewTimings() *Timings {
	t := &Timings{ciWait: NewHistogram(CIWaitBuckets), review: NewHistogram(ReviewBuckets),
		fixRounds: NewHistogram(FixRoundBuckets), toMerge: NewHistogram(TimeToMergeBuckets),
		loopStep: NewHistogram(LoopStepBuckets), storeWait: NewHistogram(StoreWaitBuckets),
		states: map[model.TaskState]*Histogram{}}
	for _, s := range model.AllTaskStates {
		t.states[s] = NewHistogram(TaskStateBuckets)
	}
	return t
}

// CIWait observes the time from a gate start to its final read (SCENARIOS OB-31).
func (t *Timings) CIWait(d time.Duration) {
	if t != nil {
		t.ciWait.Observe(d.Seconds())
	}
}

// Review observes one fanin review run (SCENARIOS OB-31).
func (t *Timings) Review(d time.Duration) {
	if t != nil {
		t.review.Observe(d.Seconds())
	}
}

// Merged observes a merge: the time since its task was created and the fix rounds of its runs (SCENARIOS OB-32).
func (t *Timings) Merged(toMerge time.Duration, fixRounds int) {
	if t != nil {
		t.toMerge.Observe(toMerge.Seconds())
		t.fixRounds.Observe(float64(fixRounds))
	}
}

// TaskStateLeft observes the time a task spent in state before a transition out of it (SCENARIOS OB-33).
func (t *Timings) TaskStateLeft(state model.TaskState, d time.Duration) {
	if t == nil {
		return
	}
	if h, ok := t.states[state]; ok {
		h.Observe(d.Seconds())
	}
}

// LoopStep observes one scheduler loop step (SCENARIOS OB-34).
func (t *Timings) LoopStep(d time.Duration) {
	if t != nil {
		t.loopStep.Observe(d.Seconds())
	}
}

// StoreWait observes the wait of a store transaction for the write connection (SCENARIOS OB-35).
func (t *Timings) StoreWait(d time.Duration) {
	if t != nil {
		t.storeWait.Observe(d.Seconds())
	}
}

// SampleRows records the row counts per table; a failed sample keeps the previous ones and counts an error
// (SCENARIOS OB-36).
func (t *Timings) SampleRows(rows map[string]int64, err error) {
	if t == nil {
		return
	}
	if err != nil {
		t.rowErrors.Add(1)
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rows = maps.Clone(rows)
}

// WithTimings adds the duration histograms and the store row counts.
func WithTimings(t *Timings) Option { return func(o *options) { o.timings = t } }

type timedHistogram struct {
	name, help string
	h          func(*Timings) *Histogram
	buckets    []float64
}

var timedHistograms = []timedHistogram{
	{"fanin_gate_ci_wait_seconds", "Time from a gate start to its final read.", func(t *Timings) *Histogram { return t.ciWait }, CIWaitBuckets},
	{"fanin_review_seconds", "Duration of a fanin review run.", func(t *Timings) *Histogram { return t.review }, ReviewBuckets},
	{"fanin_gate_fix_rounds", "Fix rounds per merged PR.", func(t *Timings) *Histogram { return t.fixRounds }, FixRoundBuckets},
	{"fanin_time_to_merge_seconds", "Time from task creation to its merge.", func(t *Timings) *Histogram { return t.toMerge }, TimeToMergeBuckets},
	{"fanin_loop_step_seconds", "Duration of a scheduler loop step.", func(t *Timings) *Histogram { return t.loopStep }, LoopStepBuckets},
	{"fanin_store_wait_seconds", "Wait of a store transaction for the write connection.", func(t *Timings) *Histogram { return t.storeWait }, StoreWaitBuckets},
}

// writeTimings renders the histograms, empty without timings, and the row counts once sampled.
func writeTimings(w *bytes.Buffer, t *Timings) {
	series := func(h *Histogram, buckets []float64, name, labels string) {
		if t == nil {
			writeSeries(w, name, labels, buckets, make([]int64, len(buckets)), 0, 0)
			return
		}
		h.write(w, name, labels)
	}
	for _, th := range timedHistograms {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s histogram\n", th.name, th.help, th.name)
		var h *Histogram
		if t != nil {
			h = th.h(t)
		}
		series(h, th.buckets, th.name, "")
	}
	const states = "fanin_task_state_seconds"
	fmt.Fprintf(w, "# HELP %s Time a task spent in a state, observed when it leaves it.\n# TYPE %s histogram\n", states, states)
	for _, s := range model.AllTaskStates {
		var h *Histogram
		if t != nil {
			h = t.states[s]
		}
		series(h, TaskStateBuckets, states, fmt.Sprintf("state=%q,", s))
	}
	var rows map[string]int64
	var errs int64
	if t != nil {
		t.mu.Lock()
		rows = t.rows
		t.mu.Unlock()
		errs = t.rowErrors.Load()
	}
	if rows != nil {
		fmt.Fprint(w, "# HELP fanin_store_rows Rows of a store table, counted on the reconcile tick.\n# TYPE fanin_store_rows gauge\n")
		for _, table := range slices.Sorted(maps.Keys(rows)) {
			fmt.Fprintf(w, "fanin_store_rows{table=%q} %d\n", table, rows[table])
		}
	}
	fmt.Fprintf(w, "# HELP fanin_store_row_errors_total Row counts of the reconcile tick that failed.\n"+
		"# TYPE fanin_store_row_errors_total counter\nfanin_store_row_errors_total %d\n", errs)
}
