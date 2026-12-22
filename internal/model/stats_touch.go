package model

import (
	"maps"
	"slices"
	"time"
)

// TouchWindow is the span from the first owner event of a touch in which further owner events belong to it
// (SCENARIOS SF-59).
const TouchWindow = 15 * time.Second

// TouchKind is what the owner did in one touch.
type TouchKind string

// The touch kinds; the kind is also the cause key of a touch that closed no question.
const (
	TouchAnswer    TouchKind = "answer"
	TouchGo        TouchKind = "go"
	TouchResume    TouchKind = "resume"
	TouchRetry     TouchKind = "retry"
	TouchRelease   TouchKind = "release"
	TouchMarkDone  TouchKind = "mark_done"
	TouchScope     TouchKind = "scope_widen"
	TouchEdit      TouchKind = "edit"
	TouchIntervene TouchKind = "intervene"
)

// touchEvents maps the owner events that touch a task to their kind.
var touchEvents = map[EventType]TouchKind{
	EventOwnerGo: TouchGo, EventTaskResumed: TouchResume, EventGateRetried: TouchRetry,
	EventTaskReleased: TouchRelease, EventTaskMarkedDone: TouchMarkDone, EventScopeWidened: TouchScope,
	EventTaskEdited: TouchEdit, EventOwnerIntervened: TouchIntervene,
}

// steerEvents are the owner events that steer the queue and are no touch.
var steerEvents = []EventType{EventTaskPrioritized, EventTaskMoved, EventTaskExpedited}

// touchOf reports the kind of touch ev is; false when it is no owner touch. An answer is one only when the owner
// closed it, not fanin.
func touchOf(ev Event) (TouchKind, bool) {
	if ev.Actor != ActorOwner {
		return "", false
	}
	if ev.Type == EventQuestionAnswered {
		return TouchAnswer, Answerer(ev.Attrs[AttrAnsweredBy]) != AnswererAuto
	}
	k, ok := touchEvents[ev.Type]
	return k, ok
}

// touches counts the owner touches and steering events of a task's events in order.
type touches struct {
	start time.Time
	open  bool
}

// note books ev on f: a touch, steering, or nothing.
func (t *touches) note(f *TaskFacts, ev Event) {
	if slices.Contains(steerEvents, ev.Type) && ev.Actor == ActorOwner {
		if ev.Attrs[AttrInheritedFrom] == "" {
			f.OwnerSteers++
		}
		return
	}
	kind, ok := touchOf(ev)
	if !ok || (t.open && ev.At.Sub(t.start) <= TouchWindow) {
		return
	}
	t.start, t.open = ev.At, true
	cause := ev.Attrs[AttrCause]
	if cause == "" {
		cause = string(kind)
	}
	f.OwnerTouches++
	if f.TouchCauses == nil {
		f.TouchCauses, f.TouchKinds = map[string]int{}, map[string]int{}
	}
	f.TouchCauses[cause]++
	f.TouchKinds[string(kind)]++
}

// TouchFree reports whether the task merged without an owner touch (SCENARIOS SF-59).
func (f TaskFacts) TouchFree() bool { return f.Outcome == OutcomeMerged && f.OwnerTouches == 0 }

// byTouch is the owner touches per cause or kind key over the tasks finished in sc (SCENARIOS SF-61).
func byTouch(tasks []TaskFacts, sc Scope, by Dimension) []Group {
	sums := map[string]int{}
	for _, f := range tasks {
		if f.FinishedAt.IsZero() || !sc.has(f.FinishedAt) {
			continue
		}
		src := f.TouchCauses
		if by == DimKind {
			src = f.TouchKinds
		}
		for k, n := range src {
			sums[k] += n
		}
	}
	out := make([]Group, 0, len(sums))
	for _, k := range slices.Sorted(maps.Keys(sums)) {
		out = append(out, Group{Key: k, Value: Value{Value: ptr(float64(sums[k])), Samples: sums[k], Coverage: ratio(sums[k], sums[k])}})
	}
	return out
}
