package model

import (
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func ownerEv(min int, typ EventType, mut func(*Event)) Event {
	return ev(min, typ, func(e *Event) {
		e.Actor = ActorOwner
		if mut != nil {
			mut(e)
		}
	})
}

func answered(min int, actor string, by Answerer, cause string) Event {
	return ev(min, EventQuestionAnswered, func(e *Event) {
		e.Actor = actor
		e.Attrs = Attrs{AttrKind: string(QuestionReal), AttrAnsweredBy: string(by)}
		if cause != "" {
			e.Attrs[AttrCause] = cause
		}
	})
}

func mergedTask(extra ...Event) Input {
	evs := []Event{ev(0, EventTaskCreated, nil), started(1, run1)}
	evs = append(evs, extra...)
	evs = append(evs, merged(60))
	return Input{Task: tid, Events: evs, Runs: []RunInfo{{ID: run1}}}
}

// TestOwnerTouchesSF59 covers SF-59: what counts as an owner touch, how touches merge and what is steering.
func TestOwnerTouchesSF59(t *testing.T) {
	sec := func(s int) time.Duration { return time.Duration(s) * time.Second }
	at2 := func(typ EventType, d time.Duration, mut func(*Event)) Event {
		e := ownerEv(10, typ, mut)
		e.At = e.At.Add(d)
		return e
	}
	tests := []struct {
		name       string
		events     []Event
		touches    int
		steers     int
		wantCauses map[string]int
		wantKinds  map[string]int
	}{
		{name: "no owner event is touch-free"},
		{name: "answered only by fanind", events: []Event{
			answered(10, "", AnswererAuto, "deadlock"), answered(11, ActorOwner, AnswererAuto, "deadlock")}},
		{name: "recommended owner answer is a touch",
			events: []Event{answered(10, ActorOwner, AnswererOwner, "needs_decision")}, touches: 1,
			wantCauses: map[string]int{"needs_decision": 1}, wantKinds: map[string]int{string(TouchAnswer): 1}},
		{name: "answer without cause takes its kind",
			events: []Event{answered(10, ActorOwner, AnswererOwner, "")}, touches: 1,
			wantCauses: map[string]int{string(TouchAnswer): 1}, wantKinds: map[string]int{string(TouchAnswer): 1}},
		{name: "answer plus resume within 15s is one touch", events: []Event{
			answered(10, ActorOwner, AnswererOwner, "env_broken"), at2(EventTaskResumed, sec(15), nil)}, touches: 1,
			wantCauses: map[string]int{"env_broken": 1}, wantKinds: map[string]int{string(TouchAnswer): 1}},
		{name: "resume after 16s is a second touch", events: []Event{
			answered(10, ActorOwner, AnswererOwner, "env_broken"), at2(EventTaskResumed, sec(16), nil)}, touches: 2,
			wantCauses: map[string]int{"env_broken": 1, string(TouchResume): 1},
			wantKinds:  map[string]int{string(TouchAnswer): 1, string(TouchResume): 1}},
		{name: "every owner event type is a touch", events: []Event{
			ownerEv(10, EventOwnerGo, nil), ownerEv(11, EventGateRetried, nil), ownerEv(12, EventTaskReleased, nil),
			ownerEv(13, EventTaskMarkedDone, nil), ownerEv(14, EventScopeWidened, nil), ownerEv(15, EventTaskEdited, nil),
			ownerEv(16, EventOwnerIntervened, nil), ownerEv(17, EventTaskResumed, nil)}, touches: 8,
			wantCauses: map[string]int{string(TouchGo): 1, string(TouchRetry): 1, string(TouchRelease): 1,
				string(TouchMarkDone): 1, string(TouchScope): 1, string(TouchEdit): 1, string(TouchIntervene): 1,
				string(TouchResume): 1},
			wantKinds: map[string]int{string(TouchGo): 1, string(TouchRetry): 1, string(TouchRelease): 1,
				string(TouchMarkDone): 1, string(TouchScope): 1, string(TouchEdit): 1, string(TouchIntervene): 1,
				string(TouchResume): 1}},
		{name: "events of fanin itself are no touch", events: []Event{
			ev(10, EventTaskResumed, nil), ev(11, EventOwnerGo, nil)}},
		{name: "steering is counted apart", events: []Event{
			ownerEv(10, EventTaskPrioritized, nil), ownerEv(11, EventTaskMoved, nil), ownerEv(12, EventTaskExpedited, nil)},
			steers: 3},
		{name: "OA-103 an inherited expedite is no steering", events: []Event{
			ownerEv(10, EventTaskExpedited, func(e *Event) { e.Attrs = Attrs{AttrInheritedFrom: "t1"} })}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := Derive(mergedTask(tc.events...))
			if f.OwnerTouches != tc.touches || f.OwnerSteers != tc.steers {
				t.Fatalf("touches/steers = %d/%d, want %d/%d", f.OwnerTouches, f.OwnerSteers, tc.touches, tc.steers)
			}
			if d := cmp.Diff(tc.wantCauses, f.TouchCauses); d != "" {
				t.Errorf("causes (-want +got):\n%s", d)
			}
			if d := cmp.Diff(tc.wantKinds, f.TouchKinds); d != "" {
				t.Errorf("kinds (-want +got):\n%s", d)
			}
			if f.TouchFree() != (tc.touches == 0) {
				t.Errorf("TouchFree = %v with %d touches", f.TouchFree(), tc.touches)
			}
		})
	}
}

// TestTouchMeasuresSF60 covers SF-60 and SF-61: the two measures and the breakdowns of owner_touches.
func TestTouchMeasuresSF60(t *testing.T) {
	sc := Window{From: at(-60), To: at(600)}.Whole()
	mk := func(id, project string, touches int, causes map[string]int) TaskFacts {
		return TaskFacts{TaskID: TaskID(id), Project: project, Outcome: OutcomeMerged, FinishedAt: at(60),
			OwnerTouches: touches, TouchCauses: causes, TouchKinds: map[string]int{string(TouchAnswer): touches}}
	}
	d := Data{Tasks: []TaskFacts{mk("a", "p", 0, nil), mk("b", "p", 2, map[string]int{"x": 2}),
		mk("c", "q", 1, map[string]int{"y": 1}), mk("d", "q", 0, nil)}}
	t.Run("SF-60_measures", func(t *testing.T) {
		if got := Compute(MeasureTouchFree, d, sc); got.Value == nil || *got.Value != 0.5 {
			t.Errorf("touch_free_ratio = %v, want 0.5", got.Value)
		}
		if got := Compute(MeasureOwnerTouches, d, sc); got.Value == nil || *got.Value != 3 {
			t.Errorf("owner_touches = %v, want 3", got.Value)
		}
	})
	t.Run("SF-61_breakdowns", func(t *testing.T) { touchBreakdowns(t, d, sc) })
}

func touchBreakdowns(t *testing.T, d Data, sc Scope) {
	t.Helper()
	if d := cmp.Diff([]string{"x", "y"}, groupKeys(Breakdown(MeasureOwnerTouches, DimCause, d, sc))); d != "" {
		t.Errorf("by cause (-want +got):\n%s", d)
	}
	byKind := Breakdown(MeasureOwnerTouches, DimKind, d, sc)
	if len(byKind) != 1 || byKind[0].Key != string(TouchAnswer) || *byKind[0].Value.Value != 3 {
		t.Errorf("by kind = %+v, want answer 3", byKind)
	}
	byProject := Breakdown(MeasureOwnerTouches, DimProject, d, sc)
	if len(byProject) != 2 || *byProject[0].Value.Value != 2 || *byProject[1].Value.Value != 1 {
		t.Errorf("by project = %+v, want p 2, q 1", byProject)
	}
	if _, err := ParseDimension(MeasureOwnerTouches, "cause"); err != nil {
		t.Errorf("cause for owner_touches: %v", err)
	}
	if _, err := ParseDimension(MeasureMerged, "cause"); err == nil {
		t.Error("cause for merged was accepted")
	}
}

func groupKeys(gs []Group) []string {
	var out []string
	for _, g := range gs {
		out = append(out, g.Key)
	}
	return out
}

// TestTouchActorsSF73 covers SF-73: everyone but fanin touches, and the facts keep the kind of actor, not the name.
func TestTouchActorsSF73(t *testing.T) {
	const person = "person-a"
	by := func(actor string, typ EventType, d time.Duration) Event {
		e := ev(10, typ, func(e *Event) { e.Actor = actor })
		e.At = e.At.Add(d)
		return e
	}
	t.Run("SF-73_actor_kinds", func(t *testing.T) {
		tests := []struct {
			name, actor string
			want        map[string]int
		}{
			{"owner key", ActorOwner, map[string]int{ActorKindOwnerKey: 1}},
			{"confirm", ActorConfirm, map[string]int{ActorKindConfirm: 1}},
			{"queue key", ActorQueue, map[string]int{ActorKindQueue: 1}},
			{"a person", person, map[string]int{ActorKindPerson: 1}},
			{"fanind", ActorFanind, nil},
			{"empty", "", nil},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				for _, e := range []Event{by(tc.actor, EventOwnerGo, 0), answered(10, tc.actor, AnswererOwner, "")} {
					f, _ := Derive(mergedTask(e))
					if d := cmp.Diff(tc.want, f.TouchActors); d != "" {
						t.Errorf("%s actors (-want +got):\n%s", e.Type, d)
					}
					if f.OwnerTouches != len(tc.want) || f.TouchFree() != (tc.want == nil) {
						t.Errorf("%s: touches = %d, touch-free = %v", e.Type, f.OwnerTouches, f.TouchFree())
					}
				}
			})
		}
	})
	t.Run("SF-73_steering_by_a_person_is_no_touch", func(t *testing.T) {
		f, _ := Derive(mergedTask(by(person, EventTaskPrioritized, 0), by(ActorFanind, EventTaskMoved, 0)))
		if f.OwnerSteers != 1 || f.OwnerTouches != 0 || f.TouchActors != nil {
			t.Errorf("steers/touches/actors = %d/%d/%v, want 1/0/nil", f.OwnerSteers, f.OwnerTouches, f.TouchActors)
		}
	})
	t.Run("SF-73_two_actors_in_one_window_are_one_touch", func(t *testing.T) {
		f, _ := Derive(mergedTask(by(person, EventOwnerGo, 0), by(ActorOwner, EventTaskResumed, TouchWindow)))
		if d := cmp.Diff(map[string]int{ActorKindPerson: 1}, f.TouchActors); d != "" || f.OwnerTouches != 1 {
			t.Errorf("touches = %d, actors (-want +got):\n%s", f.OwnerTouches, d)
		}
	})
}

// TestQueueSteeringSF98 covers SF-98: queue work before the first run and an expedite are steering, no touch.
func TestQueueSteeringSF98(t *testing.T) {
	intervened := func(min int, kind string) Event {
		return ownerEv(min, EventOwnerIntervened, func(e *Event) { e.Attrs = Attrs{AttrKind: kind} })
	}
	queueWork := func(min int) []Event {
		return []Event{ownerEv(min, EventTaskEdited, nil), ownerEv(min+1, EventScopeWidened, nil),
			intervened(min+2, InterventionTaskScopeAdd)}
	}
	const before, after = 2, 20 // run_started is at minute 10
	tests := []struct {
		name      string
		events    []Event
		touches   int
		steers    int
		wantKinds map[string]int
	}{
		{name: "edit, scope and scope add before the first run", events: queueWork(before), steers: 3},
		{name: "the same after the first run", events: queueWork(after), touches: 3, wantKinds: map[string]int{
			string(TouchEdit): 1, string(TouchScope): 1, string(TouchIntervene): 1}},
		{name: "hold interventions before the first run", events: []Event{intervened(2, InterventionHoldAdd),
			intervened(3, InterventionHoldLift), intervened(4, InterventionHoldFix)}, steers: 3},
		{name: "other interventions before the first run stay touches", events: []Event{
			intervened(2, InterventionTaskResume), intervened(3, InterventionTaskCancelReplace),
			intervened(4, InterventionAnswerOffRecommendation), intervened(5, "")},
			touches: 4, wantKinds: map[string]int{string(TouchIntervene): 4}},
		{name: "expedite before the first run", events: []Event{intervened(before, InterventionTaskExpedite)}, steers: 1},
		{name: "expedite after the first run", events: []Event{intervened(after, InterventionTaskExpedite)}, steers: 1},
		{name: "answer before the first run", events: []Event{answered(before, ActorOwner, AnswererOwner, "")},
			touches: 1, wantKinds: map[string]int{string(TouchAnswer): 1}},
		{name: "owner steps before the first run stay touches", events: []Event{ownerEv(2, EventOwnerGo, nil),
			ownerEv(3, EventTaskResumed, nil), ownerEv(4, EventGateRetried, nil), ownerEv(5, EventTaskReleased, nil),
			ownerEv(6, EventTaskMarkedDone, nil)}, touches: 5, wantKinds: map[string]int{string(TouchGo): 1,
			string(TouchResume): 1, string(TouchRetry): 1, string(TouchRelease): 1, string(TouchMarkDone): 1}},
		{name: "steering opens no touch window", events: []Event{ownerEv(before, EventTaskEdited, nil),
			ownerEv(before, EventOwnerGo, nil)}, touches: 1, steers: 1, wantKinds: map[string]int{string(TouchGo): 1}},
	}
	for _, tc := range tests {
		t.Run("SF-98_"+tc.name, func(t *testing.T) {
			evs := []Event{ev(0, EventTaskCreated, nil), started(10, run1), merged(60)}
			evs = append(evs, tc.events...)
			slices.SortStableFunc(evs, func(a, b Event) int { return a.At.Compare(b.At) })
			f, _ := Derive(Input{Task: tid, Events: evs, Runs: []RunInfo{{ID: run1}}})
			if f.OwnerTouches != tc.touches || f.OwnerSteers != tc.steers {
				t.Fatalf("touches/steers = %d/%d, want %d/%d", f.OwnerTouches, f.OwnerSteers, tc.touches, tc.steers)
			}
			if d := cmp.Diff(tc.wantKinds, f.TouchKinds); d != "" {
				t.Errorf("kinds (-want +got):\n%s", d)
			}
			// no cause attr is set, so the cause of each touch is its kind
			if d := cmp.Diff(tc.wantKinds, f.TouchCauses); d != "" {
				t.Errorf("causes (-want +got):\n%s", d)
			}
			actors := 0
			for _, n := range f.TouchActors {
				actors += n
			}
			if actors != tc.touches || f.TouchFree() != (tc.touches == 0) {
				t.Errorf("actors = %d, touch-free = %v with %d touches", actors, f.TouchFree(), tc.touches)
			}
		})
	}
}
