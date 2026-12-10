package model

import (
	"strings"
	"time"
)

// timeline follows one task's state and runs through its events (SCENARIOS SF-30 to SF-32): the time in running and
// gating, the waits of gate returns for a slot, the queued time by wait kind and the spans its runs hold a slot.
// Only closed stretches count, so the same events always give the same numbers.
type timeline struct {
	fixLane  bool
	state    TaskState
	stateAt  time.Time
	waitAt   time.Time
	kind     string
	kindAt   time.Time
	latest   RunID
	runState map[RunID]RunState
	runClass map[RunID]SlotClass
	openRun  RunID
	open     *SlotSpan
	spans    map[RunID][]SlotSpan
}

func newTimeline(fixLane bool) *timeline {
	return &timeline{fixLane: fixLane, runState: map[RunID]RunState{},
		runClass: map[RunID]SlotClass{}, spans: map[RunID][]SlotSpan{}}
}

func seconds(from, to time.Time) int64 {
	if from.IsZero() || !to.After(from) {
		return 0
	}
	return int64(to.Sub(from) / time.Second)
}

// created puts a new task in the queue.
func (tl *timeline) created(at time.Time) {
	if tl.state == "" {
		tl.state, tl.stateAt, tl.kindAt = TaskQueued, at, at
	}
}

// taskState closes the stretch of the old state and any slot wait, then enters ev.To.
func (tl *timeline) taskState(f *TaskFacts, ev Event) {
	switch tl.state {
	case TaskRunning:
		f.WorkingSeconds += seconds(tl.stateAt, ev.At)
	case TaskGating:
		f.GatingSeconds += seconds(tl.stateAt, ev.At)
	case TaskQueued:
		tl.closeKind(f, ev.At)
	}
	if !tl.waitAt.IsZero() {
		f.ReturnSlotWaitSeconds += seconds(tl.waitAt, ev.At)
		tl.waitAt = time.Time{}
	}
	tl.state, tl.stateAt = ev.To, ev.At
	if ev.To == TaskQueued {
		tl.kindAt = ev.At
	}
	tl.hold(ev.At, ev.From == TaskGating)
}

// slotWait opens a wait of a gating task; a repeat while it is open (after a restart) changes nothing.
func (tl *timeline) slotWait(f *TaskFacts, at time.Time) {
	if tl.state == TaskGating && tl.waitAt.IsZero() {
		tl.waitAt = at
		f.SlotWaits++
	}
}

// queueWaiting switches the wait kind; the kind stays across a requeue until the next event names another.
func (tl *timeline) queueWaiting(f *TaskFacts, ev Event) {
	k := ev.Attrs[AttrKind]
	if k == tl.kind {
		return
	}
	if tl.state == TaskQueued {
		tl.closeKind(f, ev.At)
		tl.kindAt = ev.At
	}
	tl.kind = k
}

func (tl *timeline) closeKind(f *TaskFacts, at time.Time) {
	if tl.kind == "" {
		return
	}
	if f.QueuedByKind == nil {
		f.QueuedByKind = map[string]int64{}
	}
	f.QueuedByKind[tl.kind] += seconds(tl.kindAt, at)
}

// runStarted makes ev's run the task's latest; the run before it holds no slot any more.
func (tl *timeline) runStarted(ev Event) {
	tl.closeSpan(ev.At)
	tl.latest = ev.RunID
	tl.runState[ev.RunID] = RunStarting
	tl.hold(ev.At, false)
}

// runMoved moves a run; an event without the state attr is read from its default "from -> to" detail.
func (tl *timeline) runMoved(f *TaskFacts, ev Event) {
	to, err := ParseRunState(ev.Attrs[AttrRunState])
	if err != nil {
		f.Legacy = true
		_, after, ok := strings.Cut(ev.Detail, " -> ")
		if !ok {
			return
		}
		if to, err = ParseRunState(after); err != nil {
			return
		}
	}
	tl.runState[ev.RunID] = to
	if ev.RunID == tl.latest {
		tl.hold(ev.At, false)
	}
}

// hold opens or closes the span of the latest run as HoldsSlot says. A span opened by a return from gating is
// a gate return; a span opened otherwise keeps the class of the run's last span.
func (tl *timeline) hold(at time.Time, fromGating bool) {
	holds := tl.latest != "" && tl.state != "" && tl.state != TaskQueued && tl.state != TaskBacklog &&
		!tl.state.Terminal() && HoldsSlot(Task{State: tl.state}, Run{State: tl.runState[tl.latest]})
	switch {
	case holds && tl.open == nil:
		class := tl.runClass[tl.latest]
		switch {
		case tl.fixLane:
			class = ClassFixLane
		case fromGating:
			class = ClassGateReturn
		case class == "":
			class = ClassFresh
		}
		tl.open, tl.openRun = &SlotSpan{Class: class, Start: at}, tl.latest
		tl.runClass[tl.latest] = class
	case !holds:
		tl.closeSpan(at)
	}
}

func (tl *timeline) closeSpan(at time.Time) {
	if tl.open == nil {
		return
	}
	tl.open.End = at
	if tl.open.End.After(tl.open.Start) {
		tl.spans[tl.openRun] = append(tl.spans[tl.openRun], *tl.open)
	}
	tl.open = nil
}

// finish ends a span still open at the end of its run; a run that has not ended keeps it open (zero End).
func (tl *timeline) finish(runs []RunInfo) {
	if tl.open == nil {
		return
	}
	for _, r := range runs {
		if r.ID != tl.openRun {
			continue
		}
		if !r.EndedAt.IsZero() {
			tl.closeSpan(maxTime(r.EndedAt, tl.open.Start))
			return
		}
	}
	tl.spans[tl.openRun] = append(tl.spans[tl.openRun], *tl.open)
	tl.open = nil
}
