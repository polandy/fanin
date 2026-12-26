package model

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Point is the value of one series bucket.
type Point struct {
	Start time.Time
	Value
}

// Series is m in every bucket of s, oldest first (SCENARIOS SF-20, SF-52).
func Series(m Measure, d Data, s Span) []Point {
	var out []Point
	for _, b := range s.Buckets() {
		out = append(out, Point{Start: b, Value: Compute(m, d, s.In(b))})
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
		for _, r := range d.Interventions {
			if sc.has(r.At) {
				part(r.Project).Interventions = append(part(r.Project).Interventions, r)
			}
		}
		for _, r := range d.Arbiter {
			if sc.has(r.At) {
				part(r.Project).Arbiter = append(part(r.Project).Arbiter, r)
			}
		}
		for _, r := range d.RedCauses {
			if sc.has(r.At) {
				part(r.Project).RedCauses = append(part(r.Project).RedCauses, r)
			}
		}
		for _, r := range d.Escapes {
			if sc.has(r.At) {
				part(r.Project).Escapes = append(part(r.Project).Escapes, r)
			}
		}
		for _, r := range d.Autonomy {
			if sc.has(r.At) {
				part(r.Project).Autonomy = append(part(r.Project).Autonomy, r)
			}
		}
	case DimFoundBy:
		for _, r := range d.Escapes {
			if sc.has(r.At) {
				part(string(r.FoundBy)).Escapes = append(part(string(r.FoundBy)).Escapes, r)
			}
		}
	case DimSize:
		for _, t := range d.Tasks {
			if !t.FinishedAt.IsZero() && sc.has(t.FinishedAt) {
				k := cmp.Or(string(t.Size), sizeUnknown)
				part(k).Tasks = append(part(k).Tasks, t)
			}
		}
	case DimModel:
		if m.splits() {
			byModelTasks(m, d.Tasks, sc, part)
			break
		}
		for _, r := range d.Tokens {
			if sc.has(r.At) {
				part(r.Model).Tokens = append(part(r.Model).Tokens, r)
			}
		}
	case DimHost:
		from, to := sc.Span()
		for _, r := range d.Slots {
			if inHour(r.Hour, from, to) > 0 {
				part(r.Host).Slots = append(part(r.Host).Slots, r)
			}
		}
	case DimLimit:
		byAutonomy(m, by, d.Autonomy, sc, part)
	case DimClass:
		if m.autonomy() {
			byAutonomy(m, by, d.Autonomy, sc, part)
			break
		}
		from, to := sc.Span()
		for _, c := range d.Classes {
			if inHour(c.Hour, from, to) > 0 {
				part(string(c.Class)).Classes = append(part(string(c.Class)).Classes, c)
			}
		}
	case DimCause:
		return byTouch(d.Tasks, sc, by)
	case DimKind:
		if m == MeasureOwnerTouches {
			return byTouch(d.Tasks, sc, by)
		}
		if m == MeasureRedCauses {
			for _, r := range d.RedCauses {
				if sc.has(r.At) {
					part(string(r.Cause)).RedCauses = append(part(string(r.Cause)).RedCauses, r)
				}
			}
			break
		}
		if m != MeasureOwnerInterventions {
			return byKind(d.Tasks, sc)
		}
		for _, r := range d.Interventions {
			if sc.has(r.At) {
				part(r.Kind).Interventions = append(part(r.Kind).Interventions, r)
			}
		}
	}
	if by == DimProject {
		from, to := sc.Span()
		for _, c := range d.Classes {
			if inHour(c.Hour, from, to) > 0 {
				part(c.Project).Classes = append(part(c.Project).Classes, c)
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

// byAutonomy puts the rows of m in the scope into the part of their class or limit.
func byAutonomy(m Measure, by Dimension, rows []AutonomyRow, sc Scope, part func(string) *Data) {
	for _, r := range rows {
		if r.Measure == m && sc.has(r.At) {
			p := part(autonomyKey(r, by))
			p.Autonomy = append(p.Autonomy, r)
		}
	}
}

// byKind is the mean queued seconds per kind over the started tasks that waited in that kind (SCENARIOS SF-34).
func byKind(tasks []TaskFacts, sc Scope) []Group {
	vals := map[string][]float64{}
	for _, f := range tasks {
		if f.FinishedAt.IsZero() || !sc.has(f.FinishedAt) || !hasStarted(f) {
			continue
		}
		for k, secs := range f.QueuedByKind {
			vals[k] = append(vals[k], float64(secs))
		}
	}
	out := make([]Group, 0, len(vals))
	for _, k := range slices.Sorted(maps.Keys(vals)) {
		n := len(vals[k])
		out = append(out, Group{Key: k, Value: Value{Value: mean(vals[k]), Samples: n, Coverage: ratio(n, n)}})
	}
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
	case m == MeasureSlotOccupancy:
		return len(p.Classes) > 0
	case m == MeasureOwnerInterventions:
		return len(p.Interventions) > 0
	case m == MeasureRedCauses:
		return len(p.RedCauses) > 0
	case m == MeasureEscapedDefects:
		return len(p.Escapes) > 0
	case m == MeasureEscapesPer100:
		return len(p.Escapes) > 0 || len(p.Tasks) > 0
	case m.arbiter():
		return len(p.Arbiter) > 0
	case m.autonomy():
		return slices.ContainsFunc(p.Autonomy, func(r AutonomyRow) bool { return r.Measure == m })
	}
	return len(p.Slots) > 0
}

// Contribution is one task behind a value: the measure over that task alone and the samples it adds.
type Contribution struct {
	TaskID  TaskID
	Project string
	Value
}

// Drill lists exactly the tasks m was computed from in sc, worst first, then by task ID (SCENARIOS SF-22): the
// samples of the contributions add up to the samples of Compute. Ledger rows without a task form one contribution
// with an empty task ID. The slot measures are per hour and have no drill-down.
func Drill(m Measure, d Data, sc Scope) ([]Contribution, error) {
	if m.perHost() {
		return nil, fmt.Errorf("%w: %s is per host; use breakdown by=host", ErrNoDrill, m)
	}
	if m == MeasureSlotOccupancy {
		return nil, fmt.Errorf("%w: %s is per hour; use breakdown by=project or by=class", ErrNoDrill, m)
	}
	if m == MeasureEscapesPer100 {
		return nil, fmt.Errorf("%w: %s is a rate of the window; drill down %s", ErrNoDrill, m, MeasureEscapedDefects)
	}
	type key struct {
		id      TaskID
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
	for _, r := range d.Interventions {
		k := key{r.TaskID, r.Project}
		part(k).Interventions = append(part(k).Interventions, r)
	}
	for _, r := range d.Arbiter {
		k := key{r.TaskID, r.Project}
		part(k).Arbiter = append(part(k).Arbiter, r)
	}
	for _, r := range d.RedCauses {
		k := key{r.TaskID, r.Project}
		part(k).RedCauses = append(part(k).RedCauses, r)
	}
	for _, r := range d.Escapes {
		k := key{r.TaskID, r.Project}
		part(k).Escapes = append(part(k).Escapes, r)
	}
	forEachAutonomy(d.Autonomy, func(r AutonomyRow) {
		p := part(key{r.TaskID, r.Project})
		p.Autonomy = append(p.Autonomy, r)
	})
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
	GapNoPrices       GapKind = "no_prices"
	GapBusyUnknown    GapKind = "busy_unknown"
)

// Gap is one reason with the number of facts, events, ledger rows or slot hours it affects.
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
	var slotBusy, classBusy int64
	for _, h := range d.Slots {
		slotBusy += h.Busy
		if h.Available == 0 {
			idle++
		}
	}
	for _, c := range d.Classes {
		classBusy += c.Busy
	}
	// With no priced row at all, no price is configured: one gap says so instead of counting rows twice.
	var noPrices, busyUnknown int64
	if unpriced == int64(len(d.Tokens)) {
		noPrices, unpriced = unpriced, 0
	}
	if slotBusy == 0 && classBusy > 0 {
		busyUnknown = int64(len(d.Slots))
	}
	add(GapStaleFacts, stale)
	add(GapEventsBehind, wm.EventSeq-wm.LastSeq)
	add(GapLegacyFacts, legacy)
	add(GapUnpricedTokens, unpriced)
	add(GapNoCapacity, idle)
	add(GapNoPrices, noPrices)
	add(GapBusyUnknown, busyUnknown)
	return out
}
