package model

import (
	"math"
	"time"
)

// Bound is a target: the value should stay at or above Min and at or below Max; nil leaves a side open.
type Bound struct {
	Min, Max *float64
}

// Regression is when a measure counts as worse than the window before it.
type Regression struct {
	// Relative is the share a value may move in its bad direction before it is a regression.
	Relative float64
	// MinSample is how many samples a value needs to be judged at all.
	MinSample int
}

// Targets are the bounds per measure and the regression rule.
type Targets struct {
	Bounds     map[Measure]Bound
	Regression Regression
	// SonnetMaxDiffLines is the largest diff of a merge flagged "likely solvable by sonnet".
	SonnetMaxDiffLines int64
}

// The owner's initial targets (2026-12-02), to revisit after four weeks.
const (
	defaultCycleP50     = 45 * time.Minute
	defaultCycleP85     = 2 * time.Hour
	defaultFirstReview  = 0.60
	defaultZeroTouch    = 0.40
	defaultTouchFree    = 0.40
	defaultTokensMerge  = 1_500_000
	defaultCIRed        = 0.10
	defaultSlotMin      = 0.35
	defaultSlotMax      = 0.80
	defaultRegressRel   = 0.20
	defaultRegressMinSz = 20
)

// DefaultTargets are the targets of a config without a stats section (SCENARIOS SF-24).
func DefaultTargets() Targets {
	max := func(v float64) Bound { return Bound{Max: &v} }
	min := func(v float64) Bound { return Bound{Min: &v} }
	lo, hi := defaultSlotMin, defaultSlotMax
	return Targets{
		Bounds: map[Measure]Bound{
			MeasureCycleP50:        max(defaultCycleP50.Seconds()),
			MeasureCycleP85:        max(defaultCycleP85.Seconds()),
			MeasureFirstReview:     min(defaultFirstReview),
			MeasureZeroTouch:       min(defaultZeroTouch),
			MeasureTouchFree:       min(defaultTouchFree),
			MeasureTokensPerMerge:  max(defaultTokensMerge),
			MeasureCIRed:           max(defaultCIRed),
			MeasureSlotUtilisation: {Min: &lo, Max: &hi},
		},
		Regression:         Regression{Relative: defaultRegressRel, MinSample: defaultRegressMinSz},
		SonnetMaxDiffLines: DefaultSonnetMaxDiffLines,
	}
}

// Status is how a measure stands against its target and the window before.
type Status string

// The statuses.
const (
	StatusOK            Status = "ok"
	StatusMissed        Status = "missed"
	StatusRegressed     Status = "regressed"
	StatusTooLittleData Status = "too_little_data"
	StatusNotJudged     Status = "not_judged"
)

// Assessment is the judgement of one measure.
type Assessment struct {
	Status Status
	// Target is the measure's bound; nil without one.
	Target *Bound
	// Regressed is set when a bounded value moved in its bad direction past the rule, also where it missed its target.
	Regressed bool
	// Change is (value - previous) / |previous|; nil without a comparable previous value.
	Change *float64
}

// badSign is +1 where an increase is bad, -1 where a decrease is bad and 0 where neither is (a band).
func (m Measure) badSign() float64 {
	switch m {
	case MeasureSlotUtilisation:
		return 0
	case MeasureMerged, MeasureFirstReview, MeasureZeroTouch, MeasureTouchFree:
		return -1
	}
	return 1
}

// Assess judges cur against the target of m and against prev, the same span before (SCENARIOS SF-25, SF-72).
// A measure without a bound is not judged; its change is still set.
func (t Targets) Assess(m Measure, cur, prev Value) Assessment {
	var out Assessment
	if b, ok := t.Bounds[m]; ok {
		out.Target = &b
	}
	out.Change = t.change(cur, prev)
	if out.Target == nil {
		out.Status = StatusNotJudged
		return out
	}
	if cur.Value == nil || cur.Samples < t.Regression.MinSample {
		out.Status = StatusTooLittleData
		return out
	}
	out.Regressed = out.Change != nil && m.badSign()**out.Change > t.Regression.Relative
	switch {
	case !out.Target.holds(*cur.Value):
		out.Status = StatusMissed
	case out.Regressed:
		out.Status = StatusRegressed
	default:
		out.Status = StatusOK
	}
	return out
}

// change is (cur - prev) / |prev|; nil unless both sides have a value and enough samples and prev is not 0.
func (t Targets) change(cur, prev Value) *float64 {
	if cur.Value == nil || cur.Samples < t.Regression.MinSample {
		return nil
	}
	if prev.Value == nil || prev.Samples < t.Regression.MinSample || *prev.Value == 0 {
		return nil
	}
	return ptr((*cur.Value - *prev.Value) / math.Abs(*prev.Value))
}

func (b Bound) holds(v float64) bool {
	return (b.Min == nil || v >= *b.Min) && (b.Max == nil || v <= *b.Max)
}

// slePercentile is the share of merged tasks the service level expectation covers.
const slePercentile = 0.85

// SLE is the service level expectation: slePercentile of the merged tasks merge within the target after their start.
type SLE struct {
	Percentile float64
	// TargetSeconds is the cycle time p85 target; nil without one.
	TargetSeconds *float64
	// Observed is the cycle time p85 of the scope; nil without samples.
	Observed *float64
	// WithinTarget is the share of the scope's merged tasks whose cycle time is within the target.
	WithinTarget *float64
	Samples      int
	// Met is whether Observed is within the target; nil when either is unknown.
	Met *bool
}

// SLE reads the service level expectation over the scope (SCENARIOS SF-26).
func (t Targets) SLE(d Data, sc Scope) SLE {
	v := Compute(MeasureCycleP85, d, sc)
	out := SLE{Percentile: slePercentile, Observed: v.Value, Samples: v.Samples}
	b, ok := t.Bounds[MeasureCycleP85]
	if !ok || b.Max == nil {
		return out
	}
	out.TargetSeconds = b.Max
	if v.Value == nil {
		return out
	}
	within := 0
	for _, f := range d.Tasks {
		if f.FinishedAt.IsZero() || !sc.has(f.FinishedAt) || !isMerged(f) {
			continue
		}
		if c, ok := cycle(f); ok && c <= *b.Max {
			within++
		}
	}
	out.WithinTarget = ratio(within, v.Samples)
	out.Met = ptrBool(*v.Value <= *b.Max)
	return out
}

func ptrBool(b bool) *bool { return &b }
