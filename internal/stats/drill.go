package stats

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Point is the value of one series bucket.
type Point struct {
	Start time.Time
	Value
}

// Series is m in every bucket of w, oldest first (SCENARIOS SF-20).
func Series(m Measure, d Data, w Window, unit time.Duration) []Point {
	var out []Point
	for _, b := range w.Buckets(unit) {
		out = append(out, Point{Start: b, Value: Compute(m, d, w.In(b, unit))})
	}
	return out
}

// Group is the value of one breakdown key.
type Group struct {
	Key string
	Value
}

// Breakdown is m per key of by, ordered by key (SCENARIOS SF-21). A key is listed when the scope holds a row of it:
// a finished task, a ledger row, a CI run or a slot hour.
func Breakdown(m Measure, by Dimension, d Data, sc Scope) []Group {
	parts := map[string]*Data{}
	part := func(k string) *Data {
		p := parts[k]
		if p == nil {
			p = &Data{}
			parts[k] = p
		}
		return p
	}
	switch by {
	case DimProject:
		for _, t := range d.Tasks {
			if !t.FinishedAt.IsZero() && sc.has(t.FinishedAt) {
				part(t.Project).Tasks = append(part(t.Project).Tasks, t)
			}
		}
		for _, r := range d.Tokens {
			if sc.has(r.At) {
				part(r.Project).Tokens = append(part(r.Project).Tokens, r)
			}
		}
		for _, r := range d.CI {
			if sc.has(r.At) {
				part(r.Project).CI = append(part(r.Project).CI, r)
			}
		}
	case DimModel:
		for _, r := range d.Tokens {
			if sc.has(r.At) {
				part(r.Model).Tokens = append(part(r.Model).Tokens, r)
			}
		}
	case DimHost:
		from, to := sc.Span()
		for _, r := range d.Slots {
			if r.Hour.Add(time.Hour).After(from) && r.Hour.Before(to) {
				part(r.Host).Slots = append(part(r.Host).Slots, r)
			}
		}
	}
	out := make([]Group, 0, len(parts))
	for k, p := range parts {
		v := Compute(m, *p, sc)
		if m.feeds(*p) {
			out = append(out, Group{Key: k, Value: v})
		}
	}
	slices.SortFunc(out, func(a, b Group) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// feeds reports whether p holds a row of m's source, so a project with only ledger rows is no merged row.
func (m Measure) feeds(p Data) bool {
	switch {
	case taskDefs[m].include != nil:
		return len(p.Tasks) > 0
	case m == MeasureTokens:
		return len(p.Tokens) > 0
	case m == MeasureCIRed:
		return len(p.CI) > 0
	}
	return len(p.Slots) > 0
}

// Contribution is one task behind a value: the measure over that task alone and the samples it adds.
type Contribution struct {
	TaskID  model.TaskID
	Project string
	Value
}

// Drill lists exactly the tasks m was computed from in sc, worst first, then by task ID (SCENARIOS SF-22): the
// samples of the contributions add up to the samples of Compute. Ledger rows without a task form one contribution
// with an empty task ID. Slot utilisation belongs to hosts and has no drill-down.
func Drill(m Measure, d Data, sc Scope) ([]Contribution, error) {
	if m == MeasureSlotUtilisation {
		return nil, fmt.Errorf("%w: %s is per host; use breakdown by=host", ErrNoDrill, m)
	}
	type key struct {
		id      model.TaskID
		project string
	}
	parts := map[key]*Data{}
	part := func(k key) *Data {
		p := parts[k]
		if p == nil {
			p = &Data{}
			parts[k] = p
		}
		return p
	}
	for _, t := range d.Tasks {
		k := key{t.TaskID, t.Project}
		part(k).Tasks = append(part(k).Tasks, t)
	}
	for _, r := range d.Tokens {
		k := key{r.TaskID, r.Project}
		part(k).Tokens = append(part(k).Tokens, r)
	}
	for _, r := range d.CI {
		k := key{r.TaskID, r.Project}
		part(k).CI = append(part(k).CI, r)
	}
	var out []Contribution
	for k, p := range parts {
		if v := Compute(m, *p, sc); v.Samples > 0 {
			out = append(out, Contribution{TaskID: k.id, Project: k.project, Value: v})
		}
	}
	slices.SortFunc(out, func(a, b Contribution) int {
		va, vb := valueOr(a.Value.Value), valueOr(b.Value.Value)
		if va != vb {
			if (va > vb) == m.LowerIsBetter() {
				return -1
			}
			return 1
		}
		return strings.Compare(string(a.TaskID), string(b.TaskID))
	})
	return out, nil
}

// HealthRange is the window the health route measures coverage and gaps over (SCENARIOS SF-23).
const HealthRange = Range30d

// GapKind names why a stats number may be incomplete.
type GapKind string

// Gap kinds the health route reports.
const (
	GapStaleFacts     GapKind = "stale_facts"
	GapEventsBehind   GapKind = "events_behind"
	GapLegacyFacts    GapKind = "legacy_facts"
	GapUnpricedTokens GapKind = "unpriced_tokens"
	GapNoCapacity     GapKind = "no_capacity"
)

// Gap is one reason with the number of facts, events, ledger rows or hours it affects.
type Gap struct {
	Kind  GapKind
	Count int64
}

// Gaps lists what makes the numbers over d incomplete, in kind order; empty when nothing does (SCENARIOS SF-23).
func Gaps(wm Watermark, d Data) []Gap {
	var out []Gap
	add := func(k GapKind, n int64) {
		if n > 0 {
			out = append(out, Gap{Kind: k, Count: n})
		}
	}
	var stale, legacy, unpriced, idle int64
	for _, f := range d.Tasks {
		if f.Version != FactsVersion {
			stale++
		}
		if f.Legacy {
			legacy++
		}
	}
	// An old watermark version means a rebuild is due even without facts in the window.
	if wm.FactsVersion != FactsVersion && stale == 0 {
		stale = 1
	}
	for _, r := range d.Tokens {
		if r.USD == nil {
			unpriced++
		}
	}
	for _, h := range d.Slots {
		if h.Available == 0 {
			idle++
		}
	}
	add(GapStaleFacts, stale)
	add(GapEventsBehind, wm.EventSeq-wm.LastSeq)
	add(GapLegacyFacts, legacy)
	add(GapUnpricedTokens, unpriced)
	add(GapNoCapacity, idle)
	return out
}
