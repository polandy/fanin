package model

import (
	"math"
	"slices"
	"time"
)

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

// computeInterventions counts the owner interventions in the scope; none is a count of zero.
func computeInterventions(rows []InterventionRow, sc Scope) Value {
	n := 0
	for _, r := range rows {
		if sc.has(r.At) {
			n++
		}
	}
	return Value{Value: ptr(float64(n)), Samples: n, Coverage: ratio(n, n)}
}

// computeRedCauses counts the red verdicts in the scope; none is a count of zero.
func computeRedCauses(rows []RedCauseRow, sc Scope) Value {
	n := 0
	for _, r := range rows {
		if sc.has(r.At) {
			n++
		}
	}
	return Value{Value: ptr(float64(n)), Samples: n, Coverage: ratio(n, n)}
}

// computeEscapes counts the escaped defects created in the scope; none is a count of zero (SCENARIOS SF-104).
func computeEscapes(rows []EscapeRow, sc Scope) Value {
	n := 0
	for _, r := range rows {
		if sc.has(r.At) {
			n++
		}
	}
	return Value{Value: ptr(float64(n)), Samples: n, Coverage: ratio(n, n)}
}

// computeEscapesPer100 is the escaped defects times 100 over the merges in the scope; no value without a merge
// (SCENARIOS SF-105). Its samples are the merges.
func computeEscapesPer100(d Data, sc Scope) Value {
	merges := computeTasks(MeasureMerged, taskDefs[MeasureMerged], d.Tasks, sc).Samples
	if merges == 0 {
		return Value{}
	}
	escapes := computeEscapes(d.Escapes, sc).Samples
	return Value{Value: ptr(float64(escapes) * 100 / float64(merges)), Samples: merges, Coverage: ratio(merges, merges)}
}

// computeArbiter counts the arbiter rows of m in the scope; the agreement is agreed over answered, none without an answer.
func computeArbiter(m Measure, rows []ArbiterRow, sc Scope) Value {
	var raised, agreed, differed int
	for _, r := range rows {
		if !sc.has(r.At) {
			continue
		}
		switch r.Outcome {
		case ArbiterRaised:
			raised++
		case ArbiterAgreed:
			agreed++
		case ArbiterDiffered:
			differed++
		}
	}
	answered := agreed + differed
	switch m {
	case MeasureArbiterRulings:
		return Value{Value: ptr(float64(raised)), Samples: raised, Coverage: ratio(raised, raised)}
	case MeasureArbiterAnswered:
		return Value{Value: ptr(float64(answered)), Samples: answered, Coverage: ratio(answered, answered)}
	case MeasureArbiterAgreed:
		return Value{Value: ptr(float64(agreed)), Samples: agreed, Coverage: ratio(agreed, agreed)}
	}
	return Value{Value: ratio(agreed, answered), Samples: answered, Coverage: ratio(answered, answered)}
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

// inHour is the part of the hour starting at h inside [from, to), as a fraction of an hour.
func inHour(h, from, to time.Time) float64 {
	lo, hi := maxTime(from, h), minTime(to, h.Add(time.Hour))
	if !hi.After(lo) {
		return 0
	}
	return hi.Sub(lo).Seconds() / time.Hour.Seconds()
}

// computeOccupancy is the mean number of slots held over the scope: held slot-seconds by the scope's seconds
// (SCENARIOS SF-34). Without a held hour it has no value.
func computeOccupancy(rows []ClassHour, sc Scope) Value {
	from, to := sc.Span()
	var busy float64
	n := 0
	for _, r := range rows {
		if frac := inHour(r.Hour, from, to); frac > 0 {
			n++
			busy += float64(r.Busy) * frac
		}
	}
	out := Value{Samples: n, Coverage: ratio(n, n)}
	if n > 0 && to.After(from) {
		out.Value = ptr(busy / to.Sub(from).Seconds())
	}
	return out
}

// computePeak is the most runs alive on one host at once in any hour that overlaps the scope.
func computePeak(rows []SlotHour, sc Scope) Value {
	from, to := sc.Span()
	most, n := 0, 0
	for _, r := range rows {
		if inHour(r.Hour, from, to) > 0 {
			n++
			most = max(most, r.Peak)
		}
	}
	out := Value{Samples: n, Coverage: ratio(n, n)}
	if n > 0 {
		out.Value = ptr(float64(most))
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
