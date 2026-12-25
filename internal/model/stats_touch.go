package model

import (
	"maps"
	"slices"
	"time"
)

// The actor kinds of a touch; the facts keep the kind, never the actor's name (SCENARIOS SF-73).
const (
	ActorKindOwnerKey = "owner_key"
	ActorKindConfirm  = "confirm"
	ActorKindQueue    = "queue"
	ActorKindPerson   = "person"
)

// touchActor is the kind of actor when it is someone other than fanin; false for fanin and no actor.
func touchActor(actor string) (kind string, ok bool) {
	switch actor {
	case "", ActorFanind:
		return "", false
	case ActorOwner:
		return ActorKindOwnerKey, true
	case ActorConfirm:
		return ActorKindConfirm, true
	case ActorQueue:
		return ActorKindQueue, true
	default:
		return ActorKindPerson, true
	}
}

// TouchWindow is the span from the first event of a touch in which further events belong to it
// (SCENARIOS SF-59).
const TouchWindow = 15 * time.Second

// TouchKind is what someone other than fanin did in one touch.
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

// touchEvents maps the events that touch a task to their kind.
var touchEvents = map[EventType]TouchKind{
	EventOwnerGo: TouchGo, EventTaskResumed: TouchResume, EventGateRetried: TouchRetry,
	EventTaskReleased: TouchRelease, EventTaskMarkedDone: TouchMarkDone, EventScopeWidened: TouchScope,
	EventTaskEdited: TouchEdit, EventOwnerIntervened: TouchIntervene,
}

// steerEvents are the events that steer the queue and are no touch.
var steerEvents = []EventType{EventTaskPrioritized, EventTaskMoved, EventTaskExpedited}

// queueInterventions are the owner_intervened kinds that are queue work while the task has no run.
var queueInterventions = []string{InterventionTaskScopeAdd, InterventionHoldAdd, InterventionHoldLift, InterventionHoldFix}

// steers reports whether ev is queue work and no touch; started is whether the task's first run started before it.
func steers(ev Event, started bool) bool {
	if slices.Contains(steerEvents, ev.Type) {
		return true
	}
	kind := ev.Attrs[AttrKind]
	if ev.Type == EventOwnerIntervened && kind == InterventionTaskExpedite {
		return true
	}
	if started {
		return false
	}
	switch ev.Type {
	case EventTaskEdited, EventScopeWidened:
		return true
	case EventOwnerIntervened:
		return slices.Contains(queueInterventions, kind)
	}
	return false
}

// touchOf reports the kind of touch ev is, whoever acted; false when it is none. An answer is one only when fanin
// did not close it.
func touchOf(ev Event) (TouchKind, bool) {
	if ev.Type == EventQuestionAnswered {
		return TouchAnswer, Answerer(ev.Attrs[AttrAnsweredBy]) != AnswererAuto
	}
	k, ok := touchEvents[ev.Type]
	return k, ok
}

// touches counts the touches and steering events, by anyone who is not fanin, of a task's events in order.
type touches struct {
	start time.Time
	open  bool
}

// note books ev on f: a touch, steering, or nothing.
func (t *touches) note(f *TaskFacts, ev Event) {
	actor, acted := touchActor(ev.Actor)
	if !acted {
		return
	}
	if steers(ev, f.Runs > 0) {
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
		f.TouchCauses, f.TouchKinds, f.TouchActors = map[string]int{}, map[string]int{}, map[string]int{}
	}
	f.TouchCauses[cause]++
	f.TouchKinds[string(kind)]++
	f.TouchActors[actor]++
}

// TouchFree reports whether the task merged without a touch (SCENARIOS SF-59).
func (f TaskFacts) TouchFree() bool { return f.Outcome == OutcomeMerged && f.OwnerTouches == 0 }

// byTouch is the touches by anyone who is not fanin per cause or kind key over the tasks finished in sc (SCENARIOS SF-61).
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
