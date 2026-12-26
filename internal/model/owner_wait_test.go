package model

import (
	"errors"
	"slices"
	"testing"
)

// The files and lanes the owner-wait tests share.
const (
	fileCore   = "internal/core/core.go"
	fileShared = "quality/baseline.json"
	laneCore   = "core"
	// pathInternal is the allowed_paths entry that covers fileCore.
	pathInternal = "internal/"
)

// see SCENARIOS CH-110: each kind of holder whose next step is the owner's, and the ones that are not.
func TestAwaitsOwnerKinds(t *testing.T) {
	const head, older = "h2", "h1"
	verdict := func(v GateVerdict) Event {
		v.PR = 7
		detail, attrs, err := v.Record()
		if err != nil {
			t.Fatal(err)
		}
		return Event{Seq: 1, Type: EventGateVerdict, Detail: detail, Attrs: attrs}
	}
	ready := verdict(GateVerdict{State: VerdictGreen, Ready: true, Head: head, Summary: "ready"})
	guard := verdict(GateVerdict{State: VerdictRed, Reason: ReasonGuardedPath, Head: head, Summary: "guard"})
	green := verdict(GateVerdict{State: VerdictGreen, Head: head, Summary: "green"})
	given := Event{Seq: 2, Type: EventOwnerGo}
	givenFor := func(h string) Event { return Event{Seq: 2, Type: EventOwnerGo, Attrs: Attrs{AttrHead: h}} }
	carried := Event{Seq: 3, Type: EventGoCarried, Attrs: Attrs{AttrFrom: older, AttrHead: head}}
	ended := Event{Seq: 4, Type: EventGoEnded, Attrs: Attrs{AttrFrom: head}}
	resumed := Event{Seq: 4, Type: EventTaskResumed}
	regated := ready
	regated.Seq = 5
	for _, c := range []struct {
		name string
		in   OwnerWait
		want bool
		err  error
	}{
		{name: "needs_owner_with_a_ready_verdict", in: OwnerWait{State: TaskNeedsOwner, Verdict: ready}, want: true},
		{name: "needs_owner_with_a_guard_verdict", in: OwnerWait{State: TaskNeedsOwner, Verdict: guard}, want: true},
		{name: "paused_on_an_owner_question", in: OwnerWait{State: TaskPaused, Unpark: UnparkOwner}, want: true},
		{name: "paused_on_a_hold", in: OwnerWait{State: TaskPaused, Unpark: UnparkHold}},
		{name: "gating_with_an_open_go_question_for_its_head",
			in: OwnerWait{State: TaskGating, Verdict: ready, GoAsked: true, GoHead: head}, want: true},
		{name: "gating_ready_with_a_go_question_for_an_older_head",
			in: OwnerWait{State: TaskGating, Verdict: ready, GoAsked: true, GoHead: older}, want: true},
		{name: "gating_ready_for_go_without_a_question", in: OwnerWait{State: TaskGating, Verdict: ready}, want: true},
		{name: "gating_ready_after_its_go", in: OwnerWait{State: TaskGating, Verdict: ready, Go: given}},
		{name: "gating_ready_again_with_a_go_that_still_stands",
			in: OwnerWait{State: TaskGating, Verdict: regated, Go: given}},
		{name: "gating_ready_again_with_a_go_carried_to_its_head",
			in: OwnerWait{State: TaskGating, Verdict: regated, Go: givenFor(older), Carried: carried}},
		{name: "gating_ready_again_with_a_go_for_an_older_head",
			in: OwnerWait{State: TaskGating, Verdict: regated, Go: givenFor(older)}, want: true},
		{name: "gating_ready_again_after_the_go_ended",
			in: OwnerWait{State: TaskGating, Verdict: regated, Go: given, Ended: ended}, want: true},
		{name: "gating_ready_again_after_a_resume_dropped_the_go",
			in: OwnerWait{State: TaskGating, Verdict: regated, Go: given, Resumed: resumed}, want: true},
		{name: "gating_ready_again_with_a_go_given_after_the_resume",
			in: OwnerWait{State: TaskGating, Verdict: regated, Go: given, Resumed: Event{Seq: 1, Type: EventTaskResumed}}},
		{name: "gating_ready_again_after_a_go_carried_and_ended",
			in:   OwnerWait{State: TaskGating, Verdict: regated, Go: givenFor(older), Carried: carried, Ended: ended},
			want: true},
		{name: "gating_stuck_green_with_a_go_question_for_its_head",
			in: OwnerWait{State: TaskGating, Verdict: green, GoAsked: true, GoHead: head}, want: true},
		{name: "gating_stuck_green_with_a_go_question_for_an_older_head",
			in: OwnerWait{State: TaskGating, Verdict: green, GoAsked: true, GoHead: older}},
		{name: "gating_green_that_merges_on_its_own", in: OwnerWait{State: TaskGating, Verdict: green}},
		{name: "gating_at_the_guard_check", in: OwnerWait{State: TaskGating, Verdict: guard}, want: true},
		{name: "gating_while_ci_runs", in: OwnerWait{State: TaskGating,
			Verdict: verdict(GateVerdict{State: VerdictPending, Head: head, Summary: "checks pending"})}},
		{name: "gating_red_while_its_fix_runs", in: OwnerWait{State: TaskGating, GoAsked: true, GoHead: head,
			Verdict: verdict(GateVerdict{State: VerdictRed, Reason: ReasonCIRed, Head: head, Summary: "ci"})}},
		{name: "gating_without_a_verdict", in: OwnerWait{State: TaskGating, GoAsked: true}},
		{name: "gating_unreadable", in: OwnerWait{State: TaskGating, GoAsked: true,
			Verdict: Event{Seq: 1, Type: EventGateVerdict, Detail: "garbage"}}, err: ErrMalformedVerdict},
		{name: "running", in: OwnerWait{State: TaskRunning, Verdict: ready, GoAsked: true, GoHead: head}},
	} {
		t.Run("CH-110_"+c.name, func(t *testing.T) {
			got, err := AwaitsOwner(c.in)
			if got != c.want || !errors.Is(err, c.err) {
				t.Errorf("AwaitsOwner = %v, %v; want %v, %v", got, err, c.want, c.err)
			}
		})
	}
}

// exceptShared is prefixOverlap with fileShared reserving nothing and an empty list overlapping all, as
// scope.PathsOverlapExcept does.
func exceptShared(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	drop := func(p []string) []string {
		return slices.DeleteFunc(slices.Clone(p), func(s string) bool { return s == fileShared })
	}
	return prefixOverlap(drop(a), drop(b))
}

// see SCENARIOS CH-111, CH-112, CH-113: a holder that waits on the owner holds only its files, up to the cap.
func TestAdmitBesideOwnerWaits(t *testing.T) {
	lanes := Limits{Active: 1, Parked: 2, Serial: true, Slots: 2, Lanes: []string{laneCore}, DefaultLane: laneCore,
		Overlap: exceptShared}
	optimistic := Limits{Active: 1, Parked: 2, Serial: true, Optimistic: true, Slots: 2, Overlap: exceptShared}
	disjoint := Limits{Active: 1, Parked: 2, Serial: true, Disjoint: true, Slots: 2, Overlap: exceptShared}
	waiting := func(id TaskID, files ...string) OpenPR {
		return OpenPR{Task: id, PR: 7, Class: ClassActive, Lane: laneCore, AwaitsOwner: true, Files: files,
			FilesRead: true, Paths: []string{pathInternal}}
	}
	unread := func(id TaskID) OpenPR {
		return OpenPR{Task: id, PR: 7, Class: ClassActive, Lane: laneCore, AwaitsOwner: true, Paths: []string{pathInternal}}
	}
	running := OpenPR{Task: "r", Class: ClassActive, Lane: laneCore, Paths: []string{"web/"}}
	task := func(paths ...string) Task { return Task{ID: "b", Shape: ShapePR, Lane: laneCore, AllowedPaths: paths} }
	for _, c := range []struct {
		name     string
		task     Task
		prs      []OpenPR
		lim      Limits
		admit    bool
		wait     TaskID
		reserved string
		capped   int
	}{
		{name: "CH-111_a_task_with_other_files_starts_in_the_waiting_holders_lane", task: task("docs/"),
			prs: []OpenPR{waiting("a", fileCore)}, lim: lanes, admit: true},
		{name: "CH-112_a_task_that_may_touch_a_reserved_file_waits_and_names_it", task: task("internal/core/"),
			prs: []OpenPR{waiting("a", "docs/x.md", fileCore)}, lim: lanes, wait: "a", reserved: fileCore},
		{name: "CH-112_a_moved_file_is_reserved_under_its_old_name", task: task("internal/old/"),
			prs: []OpenPR{waiting("a", fileCore, "internal/old/core.go")}, lim: lanes, wait: "a",
			reserved: "internal/old/core.go"},
		{name: "CH-112_a_task_without_allowed_paths_waits_behind_a_reservation", task: task(),
			prs: []OpenPR{waiting("a", fileCore)}, lim: lanes, wait: "a", reserved: fileCore},
		{name: "CH-112_a_shared_ratchet_file_reserves_nothing", task: task(fileShared),
			prs: []OpenPR{waiting("a", fileShared)}, lim: lanes, admit: true},
		{name: "CH-112_without_a_readable_diff_the_allowed_paths_reserve",
			task: task("internal/core/"), prs: []OpenPR{{Task: "a", PR: 7, Class: ClassParked, Unpark: UnparkOwner,
				Lane: laneCore, AwaitsOwner: true, Paths: []string{pathInternal}}}, lim: lanes, wait: "a",
			reserved: pathInternal},
		{name: "CH-112_a_holder_without_a_diff_or_allowed_paths_reserves_nothing", task: task("internal/core/"),
			prs: []OpenPR{{Task: "a", Class: ClassParked, Unpark: UnparkOwner, Lane: laneCore, AwaitsOwner: true}},
			lim: lanes, admit: true},
		{name: "CH-111_optimistic_a_paused_holder_frees_its_place", task: task("docs/"),
			prs: []OpenPR{{Task: "a", Class: ClassParked, Unpark: UnparkOwner, AwaitsOwner: true,
				Paths: []string{pathInternal}}, running}, lim: optimistic, admit: true},
		{name: "CH-111_optimistic_two_running_holders_still_fill_it", task: task("docs/"),
			prs: []OpenPR{running, {Task: "s", Class: ClassActive}}, lim: optimistic, wait: "r"},
		{name: "CH-111_disjoint_a_waiting_holder_frees_its_place", task: task("docs/"),
			prs: []OpenPR{waiting("a", fileCore), running}, lim: disjoint, admit: true},
		{name: "CH-113_at_max_parked_prs_waiting_holders_no_task_starts", task: task("docs/"),
			prs: []OpenPR{waiting("a", fileCore), waiting("c", fileCore)}, lim: lanes, capped: 2},
		{name: "CH-113_a_high_task_waits_at_the_cap_too", task: Task{ID: "b", Shape: ShapePR, Lane: laneCore,
			Priority: PriorityHigh, AllowedPaths: []string{"docs/"}},
			prs: []OpenPR{waiting("a", fileCore), waiting("c", fileCore)}, lim: lanes, capped: 2},
		{name: "CH-113_a_holders_continuation_passes_the_cap", task: Task{ID: "a", Shape: ShapePR, Lane: laneCore},
			prs: []OpenPR{waiting("a", fileCore), waiting("c", fileCore)}, lim: lanes, admit: true},
		{name: "CH-116_optimistic_a_task_that_may_touch_the_holders_file_starts", task: task("internal/core/"),
			prs: []OpenPR{waiting("a", fileCore)}, lim: optimistic, admit: true},
		{name: "CH-116_optimistic_a_task_without_allowed_paths_starts", task: task(),
			prs: []OpenPR{waiting("a", fileCore)}, lim: optimistic, admit: true},
		{name: "CH-116_optimistic_unread_files_a_task_inside_the_holders_allowed_paths_starts",
			task: task("internal/core/"), prs: []OpenPR{unread("a")}, lim: optimistic, admit: true},
		{name: "CH-116_optimistic_unread_files_a_task_without_allowed_paths_starts", task: task(),
			prs: []OpenPR{unread("a")}, lim: optimistic, admit: true},
		{name: "CH-116_optimistic_a_task_beside_a_waiting_and_a_running_holder_starts", task: task("internal/core/"),
			prs: []OpenPR{waiting("a", fileCore), running}, lim: optimistic, admit: true},
		{name: "CH-112_disjoint_a_task_that_may_touch_a_reserved_file_waits", task: task("internal/core/"),
			prs: []OpenPR{waiting("a", fileCore)}, lim: disjoint, wait: "a", reserved: fileCore},
		{name: "CH-112_disjoint_a_task_without_allowed_paths_waits", task: task(),
			prs: []OpenPR{waiting("a", fileCore)}, lim: disjoint, wait: "a", reserved: fileCore},
		{name: "CH-112_disjoint_unread_files_the_allowed_paths_reserve", task: task("internal/core/"),
			prs: []OpenPR{unread("a")}, lim: disjoint, wait: "a", reserved: pathInternal},
		{name: "CH-112_disjoint_unread_files_a_task_without_allowed_paths_waits", task: task(),
			prs: []OpenPR{unread("a")}, lim: disjoint, wait: "a", reserved: pathInternal},
		{name: "CH-112_lanes_unread_files_a_task_without_allowed_paths_waits", task: task(),
			prs: []OpenPR{unread("a")}, lim: lanes, wait: "a", reserved: pathInternal},
		{name: "CH-113_optimistic_at_max_parked_prs_waiting_holders_no_task_starts", task: task("docs/"),
			prs: []OpenPR{waiting("a", fileCore), waiting("c", fileCore)}, lim: optimistic, capped: 2},
		{name: "CH-111_plain_serial_keeps_the_waiting_holder", task: task("docs/"),
			prs: []OpenPR{waiting("a", fileCore)}, lim: Limits{Active: 1, Parked: 2, Serial: true, Slots: 2}, wait: "a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := Admit(c.task, c.prs, c.lim, false)
			switch {
			case got.Admit != c.admit:
				t.Fatalf("Admit = %+v, want admit %v", got, c.admit)
			case c.capped > 0:
				if !got.Ceiling || !got.OwnerCap || len(got.Parked) != c.capped || got.Cap != c.lim.Parked {
					t.Errorf("Admit = %+v, want the owner cap of %d holders", got, c.capped)
				}
			case !c.admit && (got.Wait.Task != c.wait || got.Reserved != c.reserved):
				t.Errorf("Admit = %+v, want a wait on %s reserving %q", got, c.wait, c.reserved)
			}
		})
	}
	t.Run("CH-111_a_fix_lane_task_passes_the_cap", func(t *testing.T) {
		if got := Admit(task("docs/"), []OpenPR{waiting("a", fileCore), waiting("c", fileCore)}, lanes, true); !got.Admit {
			t.Errorf("Admit = %+v, want the fix lane admitted", got)
		}
	})
}

// see SCENARIOS CH-112: a reservation is blocked by its holder; a lane wait never by a holder that waits on the owner.
func TestBlockingOwnerWaits(t *testing.T) {
	lanes := Limits{Active: 1, Parked: 3, Serial: true, Slots: 2, Lanes: []string{laneCore}, DefaultLane: laneCore,
		Overlap: exceptShared}
	a := OpenPR{Task: "a", PR: 7, Class: ClassActive, Lane: laneCore, AwaitsOwner: true, Files: []string{fileCore},
		FilesRead: true}
	r := OpenPR{Task: "r", Class: ClassActive, Lane: laneCore}
	ids := func(prs []OpenPR) []TaskID {
		var out []TaskID
		for _, o := range prs {
			out = append(out, o.Task)
		}
		return out
	}
	t.Run("CH-112_the_reservation_is_blocked_by_its_holder", func(t *testing.T) {
		task := Task{ID: "b", Shape: ShapePR, Lane: laneCore, AllowedPaths: []string{pathInternal}}
		if got := ids(Blocking(task, []OpenPR{a, r}, lanes)); !slices.Equal(got, []TaskID{"a"}) {
			t.Errorf("Blocking = %v, want [a]", got)
		}
	})
	t.Run("CH-111_a_lane_wait_is_blocked_by_the_running_holder_only", func(t *testing.T) {
		task := Task{ID: "b", Shape: ShapePR, Lane: laneCore, AllowedPaths: []string{"docs/"}}
		if got := ids(Blocking(task, []OpenPR{a, r}, lanes)); !slices.Equal(got, []TaskID{"r"}) {
			t.Errorf("Blocking = %v, want [r]", got)
		}
	})
}

// see SCENARIOS CH-112, CH-113: the waiting lines name the holder and its file, or the cap, the count and the holders.
func TestOwnerWaitReasons(t *testing.T) {
	lanes := Limits{Active: 1, Parked: 2, Serial: true, Slots: 2, Lanes: []string{laneCore}, DefaultLane: laneCore,
		Overlap: exceptShared}
	a := OpenPR{Task: "a", PR: 7, Class: ClassActive, Lane: laneCore, AwaitsOwner: true, Files: []string{fileCore},
		FilesRead: true}
	b := Task{ID: "b", Shape: ShapePR, State: TaskQueued, Lane: laneCore, AllowedPaths: []string{pathInternal}}
	t.Run("CH-112_the_queue_view_names_the_holder_and_the_file", func(t *testing.T) {
		const want = "waits on a: it waits for the owner and holds " + fileCore
		v := Evaluate(LivenessInput{Ready: []Task{b}, Open: []OpenPR{a}, Limits: lanes})
		if len(v.Skips) != 1 || v.Skips[0].Detail != want || v.Skips[0].Class != ReasonOwner {
			t.Fatalf("skips = %+v, want one with %q, class %s", v.Skips, want, ReasonOwner)
		}
		w, ok := WaitingOf(b, WaitInput{Skips: map[TaskID]Skip{"b": v.Skips[0]}, ActiveLimit: 1})
		if !ok || w.Short != "reserved by a" || w.Text != want {
			t.Errorf("waiting = %+v, want short %q, text %q", w, "reserved by a", want)
		}
	})
	t.Run("CH-116_optimistic_the_queue_view_names_no_reservation", func(t *testing.T) {
		opt := Limits{Active: 1, Parked: 2, Serial: true, Optimistic: true, Slots: 2, Overlap: exceptShared}
		v := Evaluate(LivenessInput{Ready: []Task{b}, Open: []OpenPR{a}, Limits: opt})
		if len(v.Skips) != 0 {
			t.Errorf("skips = %+v, want none beside a holder that waits for the owner", v.Skips)
		}
		if got := Blocking(b, []OpenPR{a}, opt); len(got) != 0 {
			t.Errorf("Blocking = %+v, want none", got)
		}
	})
	t.Run("CH-113_the_cap_reason_names_the_cap_the_count_and_the_holders", func(t *testing.T) {
		c := a
		c.Task = "c"
		const want = "waits (2 tasks wait for the owner, max_parked_prs is 2: a, c)"
		if got := Admit(b, []OpenPR{a, c}, lanes, false).Reason(); got != want {
			t.Errorf("Reason = %q, want %q", got, want)
		}
		if got := OwnerCapped([]OpenPR{a}, lanes); got != nil {
			t.Errorf("OwnerCapped below the cap = %+v, want none", got)
		}
	})
}
