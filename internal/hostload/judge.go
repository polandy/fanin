package hostload

import (
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

const (
	// ProbeInterval is the time between two readings of a host.
	ProbeInterval = 30 * time.Second
	// StaleAfter is the age above which a reading judges nothing.
	StaleAfter = 3 * ProbeInterval
	// SettleTime is how long a start is charged, and the time between two priority passes of a host.
	SettleTime = 3 * time.Minute
	// RoomReadings is how many readings in a row under the lower limit give room again.
	RoomReadings = 2
	// SwapFullReadings is how many readings in a row over the swap limit make a host full.
	SwapFullReadings = 2
	// LoadFullAfter is how many readings in a row at or over LoadFullAt make a host full; disk and memory need one.
	LoadFullAfter = 4
)

// Class is how a start meets the limits of a host.
type Class string

// The start classes. ClassPriority is the fix lane, a high task and a handover's fresh run; ClassStartNow is the
// owner's start now, which passes max_workers too (SCENARIOS CH-63).
const (
	ClassOrdinary Class = "ordinary"
	ClassPriority Class = "priority"
	ClassStartNow Class = "start_now"
)

// Start is a run started on a host.
type Start struct {
	At time.Time
	// Passed is the Answer.Passes it started with; set it for a priority start whose answer is no longer known.
	Passed bool
}

// Load is all the judge knows of one host; every method leaves it unchanged.
type Load struct {
	// State is what the last Observe returned; the zero State is unknown.
	State State
	// Disks are the paths whose filesystems are judged.
	Disks []string
	// Workers are the live workers of all projects on the host, MaxWorkers its limit.
	Workers, MaxWorkers int
	// Starts are the starts on the host; settled ones are ignored.
	Starts []Start
}

// State is the hysteresis of one host. The caller stores it between readings.
type State struct {
	reading                  Reading
	at                       time.Time
	disk, memory, load, swap latch
	// swapOut is the last counter seen, at swapAt.
	swapOut *uint64
	swapAt  time.Time
}

// latch is one measure: full until enough readings in a row are clear.
type latch struct {
	full        bool
	over, under int
	// overFrom is when the row over the upper limit began.
	overFrom time.Time
	gauge    gauge
	// missing is why the last reading does not judge the measure.
	missing string
}

func (l latch) next(g gauge, missing string, fullReadings int, at time.Time) latch {
	if g.kind == LimitHard && (g.full || l.full && !g.clear) {
		// What is there already holds every start, whatever the missing input is.
		missing = ""
	}
	l.gauge, l.missing = g, missing
	l.over, l.under = streak(l.over, missing == "" && g.full), streak(l.under, missing == "" && g.clear)
	if l.over == 1 {
		l.overFrom = at
	}
	switch {
	case l.over >= fullReadings:
		l.full = true
	case l.under >= RoomReadings:
		l.full = false
	}
	return l
}

func streak(n int, goesOn bool) int {
	if goesOn {
		return n + 1
	}
	return 0
}

// Observe is the state after a reading taken at at. A reading not newer than the last one changes nothing.
func (h Load) Observe(r Reading, at time.Time) State {
	s := h.State
	if !s.at.IsZero() && !at.After(s.at) {
		return s
	}
	if at.Sub(s.at) > StaleAfter {
		// Readings on both sides of a gap are not in a row.
		for _, l := range []*latch{&s.disk, &s.memory, &s.load, &s.swap} {
			l.over, l.under = 0, 0
		}
	}
	s.reading, s.at = r, at
	n := h.unsettled(at)
	g, missing := diskGauge(r, h.Disks)
	s.disk = s.disk.next(g, missing, 1, at)
	g, missing = memoryGauge(r, n)
	s.memory = s.memory.next(g, missing, 1, at)
	g, missing = loadGauge(r, n)
	s.load = s.load.next(g, missing, LoadFullAfter, at)
	return s.observeSwap(r.SwapOut, at)
}

func (s State) observeSwap(counter *uint64, at time.Time) State {
	switch {
	case counter == nil:
		s.swap = s.swap.next(gauge{}, "the reading has no swap_out", SwapFullReadings, at)
		return s
	case s.swapOut != nil:
		g, missing := swapGauge(*s.swapOut, *counter, at.Sub(s.swapAt))
		s.swap = s.swap.next(g, missing, SwapFullReadings, at)
	default:
		// The first counter gives no rate yet and holds nothing.
		s.swap.missing = ""
	}
	s.swapOut, s.swapAt = counter, at
	return s
}

// Verdict is a host's state with the measure that decided it.
type Verdict struct {
	State   model.HostLoadState
	Measure model.HostMeasure
	// Value and Limit are in Unit; both are zero when Reason names a missing field.
	Value, Limit float64
	Unit         Unit
	Kind         LimitKind
	// Path is the judged path of a disk verdict.
	Path string
	// For is how long the load of a full host has been over its limit, to the newest reading; zero otherwise.
	For time.Duration
	// Reason says why the state is unknown; empty otherwise.
	Reason string
}

// Judge says whether the host is room, full or unknown at now. Room carries the charged load per core.
func (h Load) Judge(now time.Time) Verdict {
	return h.decide(h.holds(now, true), now)
}

// Answer says whether a start may go to a host.
type Answer struct {
	Start bool
	// Passes is a start past a soft limit or an unknown reading; it uses up the host's pass for SettleTime.
	Passes bool
	// Verdict is what decided; for a held start it counts the charge of that start too.
	Verdict Verdict
}

// Admit says whether a start of class may go to the host at now. An unknown class is held like an ordinary one.
func (h Load) Admit(class Class, now time.Time) Answer {
	holds := append(h.holds(now, class != ClassStartNow), h.chargeHolds(now)...)
	slices.SortStableFunc(holds, func(a, b Verdict) int { return measureOrder(a) - measureOrder(b) })
	v := h.decide(holds, now)
	if v.State == model.HostLoadRoom {
		return Answer{Start: true, Verdict: v}
	}
	passes := (class == ClassPriority || class == ClassStartNow) && v.Kind == LimitSoft && !h.passUsed(now)
	return Answer{Start: passes, Passes: passes, Verdict: v}
}

func measureOrder(v Verdict) int { return slices.Index(model.AllHostMeasures, v.Measure) }

// decide picks the verdict that binds most: a hard limit, then an unknown, then a soft limit; none is room.
func (h Load) decide(holds []Verdict, now time.Time) Verdict {
	for _, binds := range []func(Verdict) bool{
		func(v Verdict) bool { return v.Kind == LimitHard },
		func(v Verdict) bool { return v.State == model.HostLoadUnknown },
		func(Verdict) bool { return true },
	} {
		if i := slices.IndexFunc(holds, binds); i >= 0 {
			return holds[i]
		}
	}
	g, _ := loadGauge(h.State.reading, h.unsettled(now))
	v := verdictOf(model.HostMeasureLoad, g)
	v.State, v.Limit = model.HostLoadRoom, g.fullAt
	return v
}

// holds are the measures that are full or unknown at now.
func (h Load) holds(now time.Time, workers bool) []Verdict {
	var out []Verdict
	if workers && h.Workers >= h.MaxWorkers {
		out = append(out, Verdict{State: model.HostLoadFull, Measure: model.HostMeasureWorkers, Unit: UnitWorkers,
			Value: float64(h.Workers), Limit: float64(h.MaxWorkers), Kind: LimitHard})
	}
	s := h.State
	if !s.fresh(now) {
		return append(out, s.stale(now))
	}
	for _, m := range []struct {
		name model.HostMeasure
		latch
	}{
		{model.HostMeasureDisk, s.disk}, {model.HostMeasureMemory, s.memory},
		{model.HostMeasureLoad, s.load}, {model.HostMeasureSwap, s.swap},
	} {
		switch {
		case m.missing != "":
			out = append(out, Verdict{State: model.HostLoadUnknown, Measure: m.name, Kind: LimitSoft, Reason: m.missing})
		case m.full:
			v := verdictOf(m.name, m.gauge)
			if m.name == model.HostMeasureLoad && m.over > 0 {
				v.For = s.at.Sub(m.overFrom)
			}
			out = append(out, v)
		}
	}
	return out
}

// chargeHolds are the limits one more start would reach.
func (h Load) chargeHolds(now time.Time) []Verdict {
	if !h.State.fresh(now) {
		return nil
	}
	var out []Verdict
	n := h.unsettled(now) + 1
	if g, missing := memoryGauge(h.State.reading, n); g.full && (missing == "" || g.kind == LimitHard) {
		out = append(out, verdictOf(model.HostMeasureMemory, g))
	}
	if g, missing := loadGauge(h.State.reading, n); missing == "" && g.full {
		out = append(out, verdictOf(model.HostMeasureLoad, g))
	}
	return out
}

func verdictOf(m model.HostMeasure, g gauge) Verdict {
	return Verdict{State: model.HostLoadFull, Measure: m, Value: g.value, Limit: g.limit(), Unit: g.unit, Kind: g.kind,
		Path: g.path}
}

func (s State) fresh(now time.Time) bool { return !s.at.IsZero() && now.Sub(s.at) <= StaleAfter }

func (s State) stale(now time.Time) Verdict {
	v := Verdict{State: model.HostLoadUnknown, Measure: model.HostMeasureReading, Unit: UnitSeconds,
		Limit: StaleAfter.Seconds(), Kind: LimitSoft, Reason: "the host has given no reading yet"}
	if !s.at.IsZero() {
		age := now.Sub(s.at)
		v.Value, v.Reason = age.Seconds(), fmt.Sprintf("the last reading is %s old, limit %s", age, StaleAfter)
	}
	return v
}

func (h Load) unsettled(now time.Time) int {
	n := 0
	for _, s := range h.Starts {
		if now.Sub(s.At) < SettleTime {
			n++
		}
	}
	return n
}

func (h Load) passUsed(now time.Time) bool {
	return slices.ContainsFunc(h.Starts, func(s Start) bool { return s.Passed && now.Sub(s.At) < SettleTime })
}
