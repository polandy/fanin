package model

import "testing"

// optimistic are the limits of a two-slot serial_parallel optimistic project; one active and no parked PR would hold
// every further task back if those limits counted.
var optimistic = Limits{Active: 1, Parked: 0, Serial: true, Optimistic: true, Slots: 2, Overlap: prefixOverlap}

// see SCENARIOS CH-91, CH-92: with serial_parallel optimistic a task starts beside fewer than max_parallel holders,
// whatever its allowed_paths.
func TestAdmitSerialOptimistic(t *testing.T) {
	a := OpenPR{Task: "a", Class: ClassActive, Paths: []string{pathAPI}}
	c := OpenPR{Task: "c", PR: 9, Branch: "wip/c", Class: ClassParked, Unpark: UnparkOwner, Paths: []string{pathDocs}}
	task := func(paths ...string) Task { return Task{ID: "b", Shape: ShapePR, AllowedPaths: paths} }
	limits := func(edit func(*Limits)) Limits {
		l := optimistic
		edit(&l)
		return l
	}
	cases := []struct {
		name string
		task Task
		prs  []OpenPR
		lim  Limits
		fix  bool
		want Admission
	}{
		{name: "CH-91_overlapping_paths_take_a_second_slot", task: task("api/x.go"), prs: []OpenPR{a}, lim: optimistic,
			want: Admission{Admit: true}},
		{name: "CH-91_disjoint_paths_take_a_second_slot", task: task("web/"), prs: []OpenPR{a}, lim: optimistic,
			want: Admission{Admit: true}},
		{name: "CH-91_a_task_without_allowed_paths_takes_a_second_slot", task: task(), prs: []OpenPR{a}, lim: optimistic,
			want: Admission{Admit: true}},
		{name: "CH-91_a_holder_without_allowed_paths_admits_too", task: task("web/"),
			prs: []OpenPR{{Task: "a", Class: ClassActive}}, lim: optimistic, want: Admission{Admit: true}},
		{name: "CH-91_no_overlap_judge_is_needed", task: task("api/x.go"), prs: []OpenPR{a},
			lim: limits(func(l *Limits) { l.Overlap = nil }), want: Admission{Admit: true}},
		{name: "CH-91_a_parked_holder_admits_below_the_cap", task: task("docs/a.md"), prs: []OpenPR{c}, lim: optimistic,
			want: Admission{Admit: true}},
		{name: "CH-91_a_third_slot_with_max_parallel_3", task: task(), prs: []OpenPR{a, c},
			lim: limits(func(l *Limits) { l.Slots = 3 }), want: Admission{Admit: true}},
		{name: "CH-92_max_parallel_holders_refuse", task: task("web/"), prs: []OpenPR{a, c}, lim: optimistic,
			want: Admission{Wait: a, Serial: true, Optimistic: true, Holders: 2}},
		{name: "CH-92_max_parallel_holders_refuse_a_high_task_without_allowed_paths",
			task: Task{ID: "b", Shape: ShapePR, Priority: PriorityHigh}, prs: []OpenPR{a, c}, lim: optimistic,
			want: Admission{Wait: a, Serial: true, Optimistic: true, Holders: 2}},
		{name: "CH-92_no_slots_fail_closed", task: task("web/"), prs: []OpenPR{a},
			lim:  limits(func(l *Limits) { l.Slots = 0 }),
			want: Admission{Wait: a, Serial: true, Optimistic: true, Holders: 1}},
		{name: "CH-92_the_fix_lane_stays_exempt", task: task(), prs: []OpenPR{a, c}, lim: optimistic, fix: true,
			want: Admission{Admit: true}},
		{name: "CH-92_a_plan_stays_exempt", task: Task{ID: "b", Shape: ShapePlan}, prs: []OpenPR{a, c}, lim: optimistic,
			want: Admission{Admit: true}},
		{name: "CH-92_a_holder_continues", task: Task{ID: "c", Shape: ShapePR}, prs: []OpenPR{a, c}, lim: optimistic,
			want: Admission{Admit: true}},
		{name: "CH-92_a_task_that_continues_a_holders_branch_starts", task: Task{ID: "b", Shape: ShapePR, Branch: "wip/c"},
			prs: []OpenPR{a, c}, lim: optimistic, want: Admission{Admit: true}},
		{name: "CH-91_optimistic_without_serial_is_ignored", task: task("web/"), prs: []OpenPR{a},
			lim: limits(func(l *Limits) { l.Serial = false }), want: Admission{Wait: a}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Admit(tc.task, tc.prs, tc.lim, tc.fix)
			if got.Admit != tc.want.Admit || got.Wait.Task != tc.want.Wait.Task || got.Serial != tc.want.Serial ||
				got.Optimistic != tc.want.Optimistic || got.Holders != tc.want.Holders || got.Overlap || got.Unscoped ||
				got.Ceiling {
				t.Errorf("Admit = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// see SCENARIOS CH-92: a task refused at max_parallel names the count of holders in the reason and the waiting line.
func TestSerialOptimisticReason(t *testing.T) {
	t.Run("CH-92_the_reason_and_the_waiting_line_name_the_holders", func(t *testing.T) {
		prs := []OpenPR{{Task: "a", Class: ClassActive}, {Task: "c", Class: ClassActive}}
		b := Task{ID: "b", Shape: ShapePR, State: TaskQueued}
		const reason = "waits (serial project: 2 tasks hold it, max_parallel reached)"
		if got := Admit(b, prs, optimistic, false).Reason(); got != reason {
			t.Errorf("Reason = %q, want %q", got, reason)
		}
		v := Evaluate(LivenessInput{Ready: []Task{b}, Open: prs, Limits: optimistic})
		if len(v.Skips) != 1 || v.Skips[0].Kind != SkipActivePR || !v.Skips[0].Serial || v.Skips[0].Holders != 2 ||
			v.Skips[0].Detail != reason {
			t.Fatalf("skips = %+v, want one %s skip with 2 holders and the reason", v.Skips, SkipActivePR)
		}
		w, ok := WaitingOf(b, WaitInput{Skips: map[TaskID]Skip{b.ID: v.Skips[0]}, ActiveLimit: 1})
		const short = "waits on a"
		const text = short + ": serial project, 2 tasks hold it, max_parallel reached"
		if !ok || w.Kind != WaitActivePR || w.Short != short || w.Text != text {
			t.Errorf("waiting = %+v, want short %q, text %q", w, short, text)
		}
	})
}
