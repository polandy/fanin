package model

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Measure is a figure of the stats API.
type Measure string

// The measures, in the order of the summary.
const (
	MeasureMerged      Measure = "merged"
	MeasureCycleP50    Measure = "cycle_time_p50"
	MeasureCycleP85    Measure = "cycle_time_p85"
	MeasureLeadP50     Measure = "lead_time_p50"
	MeasureFirstReview Measure = "first_review_ready_ratio"
	MeasureZeroTouch   Measure = "zero_touch_ratio"
	// MeasureTouchFree is the share of merged tasks without any owner touch (SCENARIOS SF-59).
	MeasureTouchFree       Measure = "touch_free_ratio"
	MeasureRunsPerMerge    Measure = "runs_per_merge"
	MeasureTokensPerMerge  Measure = "tokens_per_merge"
	MeasureTokens          Measure = "tokens"
	MeasureRealQuestions   Measure = "real_questions"
	MeasureCIRed           Measure = "ci_red_ratio"
	MeasureSlotUtilisation Measure = "slot_utilisation"
	MeasureReturnWaitP50   Measure = "return_slot_wait_p50"
	MeasureReturnWaitP85   Measure = "return_slot_wait_p85"
	MeasurePROpenP50       Measure = "pr_open_time_p50"
	MeasurePROpenP85       Measure = "pr_open_time_p85"
	MeasureQueuedWait      Measure = "queued_wait"
	MeasureConflictNudges  Measure = "conflict_nudges_per_merge"
	MeasureSlotOccupancy   Measure = "slot_occupancy"
	MeasurePeakWorkers     Measure = "peak_workers"
	// MeasureOwnerInterventions counts the owner workarounds logged as owner_intervened (SCENARIOS OA-52).
	MeasureOwnerInterventions Measure = "owner_interventions"
	// MeasureOwnerTouches counts the owner touches of the tasks finished in the scope (SCENARIOS SF-59).
	MeasureOwnerTouches Measure = "owner_touches"
	// MeasureArbiterRulings counts the questions raised from an arbiter ruling (SCENARIOS OC-43).
	MeasureArbiterRulings Measure = "arbiter_rulings"
	// MeasureArbiterAnswered counts the owner answers to those questions.
	MeasureArbiterAnswered Measure = "arbiter_answered"
	// MeasureArbiterAgreed counts the owner answers that matched the recommended option.
	MeasureArbiterAgreed Measure = "arbiter_agreed"
	// MeasureArbiterAgreement is the share of the owner answers that matched the recommended option.
	MeasureArbiterAgreement Measure = "arbiter_agreement"
	MeasureRedCauses        Measure = "red_causes" // red gate verdicts, by kind per RedCause (SCENARIOS RC-6)
	// MeasureModelEscalations counts the model_escalated events, by kind per ladder level reached (SCENARIOS MC-12).
	MeasureModelEscalations Measure = "model_escalations"
)

// Measures lists every measure in summary order.
var Measures = []Measure{MeasureMerged, MeasureCycleP50, MeasureCycleP85, MeasureLeadP50, MeasureFirstReview,
	MeasureZeroTouch, MeasureTouchFree, MeasureRunsPerMerge, MeasureTokensPerMerge, MeasureTokens, MeasureRealQuestions, MeasureCIRed,
	MeasureSlotUtilisation, MeasureReturnWaitP50, MeasureReturnWaitP85, MeasurePROpenP50, MeasurePROpenP85,
	MeasureQueuedWait, MeasureConflictNudges, MeasureSlotOccupancy, MeasurePeakWorkers, MeasureOwnerInterventions,
	MeasureOwnerTouches, MeasureArbiterRulings, MeasureArbiterAnswered, MeasureArbiterAgreed, MeasureArbiterAgreement, MeasureRedCauses,
	MeasureModelEscalations}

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
	UnitSlots   Unit = "slots"
)

// Unit is the unit of m's value.
func (m Measure) Unit() Unit {
	switch m {
	case MeasureCycleP50, MeasureCycleP85, MeasureLeadP50, MeasureReturnWaitP50, MeasureReturnWaitP85, MeasurePROpenP50,
		MeasurePROpenP85, MeasureQueuedWait:
		return UnitSeconds
	case MeasureSlotOccupancy:
		return UnitSlots
	case MeasureFirstReview, MeasureZeroTouch, MeasureTouchFree, MeasureCIRed, MeasureSlotUtilisation, MeasureArbiterAgreement:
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
		MeasureRealQuestions, MeasureCIRed, MeasureReturnWaitP50, MeasureReturnWaitP85, MeasurePROpenP50, MeasurePROpenP85,
		MeasureQueuedWait, MeasureConflictNudges, MeasureOwnerInterventions, MeasureOwnerTouches, MeasureRedCauses, MeasureModelEscalations:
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
	DimClass   Dimension = "class"
	DimKind    Dimension = "kind"
	DimCause   Dimension = "cause"
)

// perHost marks the measures over the host slot hours, which belong to no project.
func (m Measure) perHost() bool { return m == MeasureSlotUtilisation || m == MeasurePeakWorkers }

// ParseDimension reads a by parameter for m: project for every measure but the per-host ones, host for
// slot_utilisation and peak_workers, model for tokens, class for slot_occupancy, kind for the per-kind counts.
func ParseDimension(m Measure, s string) (Dimension, error) {
	d := Dimension(s)
	ok := false
	switch d {
	case DimProject:
		ok = !m.perHost()
	case DimHost:
		ok = m.perHost()
	case DimModel:
		ok = m == MeasureTokens
	case DimClass:
		ok = m == MeasureSlotOccupancy
	case DimKind:
		ok = m == MeasureQueuedWait || m == MeasureOwnerInterventions || m == MeasureOwnerTouches || m == MeasureRedCauses ||
			m == MeasureModelEscalations
	case DimCause:
		ok = m == MeasureOwnerTouches
	}
	if !ok {
		return "", fmt.Errorf("%w by %q for metric %s; use project (host for slot_utilisation and peak_workers, model "+
			"for tokens, class for slot_occupancy, kind for queued_wait, owner_interventions, owner_touches, red_causes and model_escalations, cause for owner_touches)", ErrUnknownDimension, s, m)
	}
	return d, nil
}

// TokenRow is one ledger row as the queries read it.
type TokenRow struct {
	TaskID         TaskID
	Project, Model string
	At             time.Time
	Billable       int64
	// Count is the row's tokens by kind.
	Count TokenCount
	// RunID is the run that booked the row; empty for rows without a run and rolled-up rows.
	RunID string
	// USD is nil when the row is unpriced.
	USD *float64
}

// CIRow is one stored PR check run.
type CIRow struct {
	TaskID  TaskID
	Project string
	At      time.Time
	Red     bool
}

// InterventionRow is one owner_intervened event.
type InterventionRow struct {
	TaskID  TaskID
	Project string
	Kind    string
	At      time.Time
}

// Watermark is how far the derived tables reach: the facts' event and version, the newest event, the oldest hour
// still kept hourly and the time slot hours are computed up to.
type Watermark struct {
	LastSeq, EventSeq        int64
	FactsVersion             int
	CompactedTo, SlotHorizon time.Time
}

// Data is what the queries read: task facts by finish, ledger rows by booking, CI runs by finish, host slot hours
// and the held slot hours by project and class.
type Data struct {
	Tasks   []TaskFacts
	Tokens  []TokenRow
	CI      []CIRow
	Slots   []SlotHour
	Classes []ClassHour
	// Interventions are the owner_intervened events by time.
	Interventions []InterventionRow
	// Arbiter are the arbiter questions and their owner answers by time.
	Arbiter []ArbiterRow
	// RedCauses are the red gate verdicts with their cause by time.
	RedCauses []RedCauseRow
	// Escalations are the model_escalated events with the level they reached by time.
	Escalations []EscalationRow
	// DataFrom is the start of the first UTC day of the token ledger; zero when it is empty (SCENARIOS SF-55).
	DataFrom time.Time
}

// ForProjects keeps the rows of the projects in set; an empty set keeps all (SCENARIOS SF-53). Host slot hours
// belong to hosts and stay.
func (d Data) ForProjects(set []string) Data {
	if len(set) == 0 {
		return d
	}
	in := func(p string) bool { return slices.Contains(set, p) }
	return Data{Slots: d.Slots, DataFrom: d.DataFrom,
		Classes:       keep(d.Classes, func(r ClassHour) bool { return in(r.Project) }),
		Tasks:         keep(d.Tasks, func(r TaskFacts) bool { return in(r.Project) }),
		Tokens:        keep(d.Tokens, func(r TokenRow) bool { return in(r.Project) }),
		CI:            keep(d.CI, func(r CIRow) bool { return in(r.Project) }),
		Interventions: keep(d.Interventions, func(r InterventionRow) bool { return in(r.Project) }),
		Arbiter:       keep(d.Arbiter, func(r ArbiterRow) bool { return in(r.Project) }),
		RedCauses:     keep(d.RedCauses, func(r RedCauseRow) bool { return in(r.Project) }),
		Escalations:   keep(d.Escalations, func(r EscalationRow) bool { return in(r.Project) }),
	}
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

func gated(f TaskFacts) bool { return !f.FirstGatingAt.IsZero() }

// returnWait is the slot wait of a task whose gate return waited at all.
func returnWait(f TaskFacts) (float64, bool) {
	return float64(f.ReturnSlotWaitSeconds), f.SlotWaits > 0
}

func prOpen(f TaskFacts) (float64, bool) {
	return float64(f.PROpenSeconds), !f.PROpenedAt.IsZero()
}

func hasStarted(f TaskFacts) bool { return !f.FirstStartedAt.IsZero() }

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
		sample: func(f TaskFacts) (float64, bool) { return flag(f.FirstReview == ReviewReady), true }, agg: aggMean},
	MeasureZeroTouch: {include: isMerged, sample: func(f TaskFacts) (float64, bool) { return flag(f.ZeroTouch), true },
		agg: aggMean},
	MeasureTouchFree: {include: isMerged, sample: func(f TaskFacts) (float64, bool) { return flag(f.TouchFree()), true },
		agg: aggMean},
	MeasureOwnerTouches: {include: func(f TaskFacts) bool { return f.OwnerTouches > 0 },
		sample: func(f TaskFacts) (float64, bool) { return float64(f.OwnerTouches), true }, agg: aggSum},
	MeasureRunsPerMerge: {include: isMerged, sample: func(f TaskFacts) (float64, bool) { return float64(f.Runs), true },
		agg: aggMean},
	MeasureTokensPerMerge: {include: isMerged,
		sample: func(f TaskFacts) (float64, bool) { return float64(f.BillableTokens), true }, agg: aggMean},
	MeasureRealQuestions: {include: func(f TaskFacts) bool { return f.RealQuestions > 0 },
		sample: func(f TaskFacts) (float64, bool) { return float64(f.RealQuestions), true }, agg: aggSum},
	MeasureReturnWaitP50: {include: gated, sample: returnWait, agg: aggP50},
	MeasureReturnWaitP85: {include: gated, sample: returnWait, agg: aggP85},
	MeasurePROpenP50:     {include: isMerged, sample: prOpen, agg: aggP50},
	MeasurePROpenP85:     {include: isMerged, sample: prOpen, agg: aggP85},
	MeasureQueuedWait: {include: hasStarted,
		sample: func(f TaskFacts) (float64, bool) { return float64(f.QueuedSeconds), true }, agg: aggMean},
	MeasureConflictNudges: {include: isMerged,
		sample: func(f TaskFacts) (float64, bool) { return float64(f.Nudges[string(NudgeKindConflict)]), true },
		agg:    aggMean},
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
	case MeasureSlotOccupancy:
		return computeOccupancy(d.Classes, sc)
	case MeasurePeakWorkers:
		return computePeak(d.Slots, sc)
	case MeasureOwnerInterventions:
		return computeInterventions(d.Interventions, sc)
	case MeasureRedCauses:
		return computeRedCauses(d.RedCauses, sc)
	case MeasureModelEscalations:
		return computeEscalations(d.Escalations, sc)
	case MeasureArbiterRulings, MeasureArbiterAnswered, MeasureArbiterAgreed, MeasureArbiterAgreement:
		return computeArbiter(m, d.Arbiter, sc)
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
