package stats

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Measure is a figure of the stats API.
type Measure string

// The measures, in the order of the summary.
const (
	MeasureMerged          Measure = "merged"
	MeasureCycleP50        Measure = "cycle_time_p50"
	MeasureCycleP85        Measure = "cycle_time_p85"
	MeasureLeadP50         Measure = "lead_time_p50"
	MeasureFirstReview     Measure = "first_review_ready_ratio"
	MeasureZeroTouch       Measure = "zero_touch_ratio"
	MeasureRunsPerMerge    Measure = "runs_per_merge"
	MeasureTokensPerMerge  Measure = "tokens_per_merge"
	MeasureTokens          Measure = "tokens"
	MeasureRealQuestions   Measure = "real_questions"
	MeasureCIRed           Measure = "ci_red_ratio"
	MeasureSlotUtilisation Measure = "slot_utilisation"
)

// Measures lists every measure in summary order.
var Measures = []Measure{MeasureMerged, MeasureCycleP50, MeasureCycleP85, MeasureLeadP50, MeasureFirstReview,
	MeasureZeroTouch, MeasureRunsPerMerge, MeasureTokensPerMerge, MeasureTokens, MeasureRealQuestions, MeasureCIRed,
	MeasureSlotUtilisation}

// ParseMeasure reads a metric parameter.
func ParseMeasure(s string) (Measure, error) {
	if m := Measure(s); slices.Contains(Measures, m) {
		return m, nil
	}
	out := make([]string, len(Measures))
	for i, m := range Measures {
		out[i] = string(m)
	}
	return "", fmt.Errorf("%w %q; use one of %s", ErrUnknownMeasure, s, strings.Join(out, ", "))
}

// Unit is how a measure's value reads.
type Unit string

// The units.
const (
	UnitCount   Unit = "count"
	UnitSeconds Unit = "seconds"
	UnitRatio   Unit = "ratio"
	UnitTokens  Unit = "tokens"
)

// Unit is the unit of m's value.
func (m Measure) Unit() Unit {
	switch m {
	case MeasureCycleP50, MeasureCycleP85, MeasureLeadP50:
		return UnitSeconds
	case MeasureFirstReview, MeasureZeroTouch, MeasureCIRed, MeasureSlotUtilisation:
		return UnitRatio
	case MeasureTokensPerMerge, MeasureTokens:
		return UnitTokens
	}
	return UnitCount
}

// LowerIsBetter marks the measures whose drill-down lists the largest values first.
func (m Measure) LowerIsBetter() bool {
	switch m {
	case MeasureCycleP50, MeasureCycleP85, MeasureLeadP50, MeasureRunsPerMerge, MeasureTokensPerMerge, MeasureTokens,
		MeasureRealQuestions, MeasureCIRed:
		return true
	}
	return false
}

// Dimension is what a breakdown groups by.
type Dimension string

// The dimensions.
const (
	DimProject Dimension = "project"
	DimHost    Dimension = "host"
	DimModel   Dimension = "model"
)

// ParseDimension reads a by parameter for m: project for every measure but slot_utilisation, host for
// slot_utilisation, model for tokens.
func ParseDimension(m Measure, s string) (Dimension, error) {
	d := Dimension(s)
	ok := false
	switch d {
	case DimProject:
		ok = m != MeasureSlotUtilisation
	case DimHost:
		ok = m == MeasureSlotUtilisation
	case DimModel:
		ok = m == MeasureTokens
	}
	if !ok {
		return "", fmt.Errorf("%w by %q for metric %s; use project (host for slot_utilisation, model for tokens)",
			ErrUnknownDimension, s, m)
	}
	return d, nil
}

// TokenRow is one ledger row as the queries read it.
type TokenRow struct {
	TaskID         model.TaskID
	Project, Model string
	At             time.Time
	Billable       int64
	// USD is nil when the row is unpriced.
	USD *float64
}

// CIRow is one stored PR check run.
type CIRow struct {
	TaskID  model.TaskID
	Project string
	At      time.Time
	Red     bool
}

// Watermark is how far the derived tables reach: the facts' event and version, the newest event, the oldest hour
// still kept hourly and the time slot hours are computed up to.
type Watermark struct {
	LastSeq, EventSeq        int64
	FactsVersion             int
	CompactedTo, SlotHorizon time.Time
}

// Data is what the queries read: task facts by finish, ledger rows by booking, CI runs by finish and slot hours.
type Data struct {
	Tasks  []TaskFacts
	Tokens []TokenRow
	CI     []CIRow
	Slots  []SlotHour
}

// ForProject keeps the rows of project; empty keeps all. Slot hours belong to hosts and stay.
func (d Data) ForProject(project string) Data {
	if project == "" {
		return d
	}
	out := Data{Slots: d.Slots}
	for _, t := range d.Tasks {
		if t.Project == project {
			out.Tasks = append(out.Tasks, t)
		}
	}
	for _, r := range d.Tokens {
		if r.Project == project {
			out.Tokens = append(out.Tokens, r)
		}
	}
	for _, r := range d.CI {
		if r.Project == project {
			out.CI = append(out.CI, r)
		}
	}
	return out
}

// Value is one computed figure.
type Value struct {
	// Value is nil when nothing could be computed (no sample for a ratio, percentile or mean).
	Value *float64
	// Samples is how many tasks, ledger rows, CI runs or slot hours the value was computed from.
	Samples int
	// Coverage is the share of the candidate tasks a value could be computed for; nil without candidates.
	Coverage *float64
	// USD is the list-price equivalent of a token measure; nil for other measures and when a row is unpriced.
	USD *float64
}

type aggregate int

const (
	aggCount aggregate = iota
	aggSum
	aggMean
	aggP50
	aggP85
)

// taskDef is a measure over task facts: which finished tasks are candidates and the sample each gives.
type taskDef struct {
	include func(TaskFacts) bool
	sample  func(TaskFacts) (float64, bool)
	agg     aggregate
}

func isMerged(f TaskFacts) bool { return f.Outcome == OutcomeMerged }

func one(TaskFacts) (float64, bool) { return 1, true }

func since(from, to time.Time) (float64, bool) {
	if from.IsZero() {
		return 0, false
	}
	return to.Sub(from).Seconds(), true
}

func cycle(f TaskFacts) (float64, bool) { return since(f.FirstStartedAt, f.FinishedAt) }

func lead(f TaskFacts) (float64, bool) { return since(f.CreatedAt, f.FinishedAt) }

func flag(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

var taskDefs = map[Measure]taskDef{
	MeasureMerged:   {include: isMerged, sample: one, agg: aggCount},
	MeasureCycleP50: {include: isMerged, sample: cycle, agg: aggP50},
	MeasureCycleP85: {include: isMerged, sample: cycle, agg: aggP85},
	MeasureLeadP50:  {include: isMerged, sample: lead, agg: aggP50},
	MeasureFirstReview: {include: func(f TaskFacts) bool { return f.FirstReview.Valid() },
		sample: func(f TaskFacts) (float64, bool) { return flag(f.FirstReview == model.ReviewReady), true }, agg: aggMean},
	MeasureZeroTouch: {include: isMerged, sample: func(f TaskFacts) (float64, bool) { return flag(f.ZeroTouch), true },
		agg: aggMean},
	MeasureRunsPerMerge: {include: isMerged, sample: func(f TaskFacts) (float64, bool) { return float64(f.Runs), true },
		agg: aggMean},
	MeasureTokensPerMerge: {include: isMerged,
		sample: func(f TaskFacts) (float64, bool) { return float64(f.BillableTokens), true }, agg: aggMean},
	MeasureRealQuestions: {include: func(f TaskFacts) bool { return f.RealQuestions > 0 },
		sample: func(f TaskFacts) (float64, bool) { return float64(f.RealQuestions), true }, agg: aggSum},
}

// Compute is the value of m over the data in sc (SCENARIOS SF-19). A task counts where it finished, a ledger row
// where it was booked, a CI run where it finished, and a slot hour by its overlap with the scope.
func Compute(m Measure, d Data, sc Scope) Value {
	if def, ok := taskDefs[m]; ok {
		return computeTasks(m, def, d.Tasks, sc)
	}
	switch m {
	case MeasureTokens:
		return computeTokens(d.Tokens, sc)
	case MeasureCIRed:
		return computeCI(d.CI, sc)
	case MeasureSlotUtilisation:
		return computeSlots(d.Slots, sc)
	}
	return Value{}
}

func computeTasks(m Measure, def taskDef, tasks []TaskFacts, sc Scope) Value {
	var (
		samples    []float64
		candidates int
		usd        float64
		usdKnown   = true
	)
	for _, f := range tasks {
		if f.FinishedAt.IsZero() || !sc.has(f.FinishedAt) || !def.include(f) {
			continue
		}
		candidates++
		v, ok := def.sample(f)
		if !ok {
			continue
		}
		samples = append(samples, v)
		if f.USDEq == nil {
			usdKnown = false
		} else {
			usd += *f.USDEq
		}
	}
	out := Value{Samples: len(samples), Coverage: ratio(len(samples), candidates)}
	switch def.agg {
	case aggCount:
		out.Value = ptr(float64(len(samples)))
	case aggSum:
		var s float64
		for _, v := range samples {
			s += v
		}
		out.Value = ptr(s)
	case aggMean:
		out.Value = mean(samples)
	case aggP50:
		out.Value = percentile(samples, 0.50)
	case aggP85:
		out.Value = percentile(samples, 0.85)
	}
	if m == MeasureTokensPerMerge && usdKnown && len(samples) > 0 {
		out.USD = ptr(usd / float64(len(samples)))
	}
	return out
}

func computeTokens(rows []TokenRow, sc Scope) Value {
	var sum int64
	var usd float64
	n, known := 0, true
	for _, r := range rows {
		if !sc.has(r.At) {
			continue
		}
		n++
		sum += r.Billable
		if r.USD == nil {
			known = false
		} else {
			usd += *r.USD
		}
	}
	out := Value{Value: ptr(float64(sum)), Samples: n, Coverage: ratio(n, n)}
	if known {
		out.USD = ptr(usd)
	}
	return out
}

func computeCI(rows []CIRow, sc Scope) Value {
	var vals []float64
	for _, r := range rows {
		if sc.has(r.At) {
			vals = append(vals, flag(r.Red))
		}
	}
	return Value{Value: mean(vals), Samples: len(vals), Coverage: ratio(len(vals), len(vals))}
}

// computeSlots weights each slot hour by the part of it inside the scope.
func computeSlots(rows []SlotHour, sc Scope) Value {
	from, to := sc.Span()
	var busy, avail float64
	n := 0
	for _, r := range rows {
		lo, hi := maxTime(from, r.Hour), minTime(to, r.Hour.Add(time.Hour))
		if !hi.After(lo) {
			continue
		}
		frac := hi.Sub(lo).Seconds() / time.Hour.Seconds()
		n++
		busy += float64(r.Busy) * frac
		avail += float64(r.Available) * frac
	}
	out := Value{Samples: n, Coverage: ratio(n, n)}
	if avail > 0 {
		out.Value = ptr(busy / avail)
	}
	return out
}

func valueOr(v *float64) float64 {
	if v == nil {
		return math.Inf(-1)
	}
	return *v
}

func ptr(v float64) *float64 { return &v }

func ratio(n, of int) *float64 {
	if of == 0 {
		return nil
	}
	return ptr(float64(n) / float64(of))
}

func mean(vals []float64) *float64 {
	if len(vals) == 0 {
		return nil
	}
	var s float64
	for _, v := range vals {
		s += v
	}
	return ptr(s / float64(len(vals)))
}

// percentile is the nearest-rank percentile p of vals; nil without values.
func percentile(vals []float64, p float64) *float64 {
	if len(vals) == 0 {
		return nil
	}
	s := slices.Clone(vals)
	slices.Sort(s)
	i := int(math.Ceil(p*float64(len(s)))) - 1
	return ptr(s[max(i, 0)])
}
