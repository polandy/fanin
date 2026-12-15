package model

import (
	"slices"
	"strings"
	"testing"
)

// Paths the disjoint tests share.
const (
	pathDocs = "docs/"
	pathAPI  = "api/"
)

// prefixOverlap stands in for scope.PathsOverlap: two lists overlap when an entry is a prefix of one of the other.
func prefixOverlap(a, b []string) bool {
	return slices.ContainsFunc(a, func(x string) bool {
		return slices.ContainsFunc(b, func(y string) bool { return strings.HasPrefix(x, y) || strings.HasPrefix(y, x) })
	})
}

// see SCENARIOS CH-60: with serial_parallel disjoint a task whose paths share none with any holder takes a further slot.
func TestAdmitSerialDisjoint(t *testing.T) {
	disjoint := Limits{Active: 1, Parked: 1, Serial: true, Disjoint: true, Slots: 3, Overlap: prefixOverlap}
	holder := func(id TaskID, paths ...string) OpenPR {
		return OpenPR{Task: id, Class: ClassActive, Paths: paths}
	}
	task := func(paths ...string) Task { return Task{ID: "b", Shape: ShapePR, AllowedPaths: paths} }
	cases := []struct {
		name     string
		task     Task
		prs      []OpenPR
		lim      Limits
		fix      bool
		admit    bool
		overlap  bool
		unscoped bool
		holders  int
		wait     TaskID
	}{
		{name: "CH-60_disjoint_paths_take_a_second_slot", task: task("web/"), prs: []OpenPR{holder("a", pathAPI)},
			lim: disjoint, admit: true},
		{name: "CH-60_disjoint_from_a_holder_and_an_open_pr_takes_a_third_slot", task: task("web/"),
			prs: []OpenPR{holder("a", pathAPI), {Task: "c", PR: 9, Class: ClassParked, Unpark: UnparkOwner, Paths: []string{pathDocs}}},
			lim: disjoint, admit: true},
		{name: "CH-60_an_overlapping_holder_refuses", task: task("api/x.go"), prs: []OpenPR{holder("a", pathAPI)},
			lim: disjoint, overlap: true, wait: "a"},
		{name: "CH-60_an_overlapping_open_pr_refuses_behind_a_disjoint_holder", task: task("docs/a.md"),
			prs: []OpenPR{holder("a", pathAPI), {Task: "c", PR: 9, Class: ClassParked, Paths: []string{pathDocs}}},
			lim: disjoint, overlap: true, wait: "c"},
		{name: "CH-60_a_task_without_allowed_paths_never_counts_as_disjoint", task: task(),
			prs: []OpenPR{holder("a", pathAPI)}, lim: disjoint, overlap: true, unscoped: true, wait: "a"},
		{name: "CH-60_a_holder_without_allowed_paths_overlaps_everything", task: task("web/"),
			prs: []OpenPR{holder("a")}, lim: disjoint, overlap: true, wait: "a"},
		{name: "CH-60_no_overlap_judge_fails_closed", task: task("web/"), prs: []OpenPR{holder("a", pathAPI)},
			lim: Limits{Active: 1, Parked: 1, Serial: true, Disjoint: true, Slots: 3}, overlap: true, wait: "a"},
		{name: "CH-60_max_parallel_holders_refuse_a_disjoint_task", task: task("web/"),
			prs: []OpenPR{holder("a", pathAPI), holder("c", pathDocs)},
			lim: Limits{Serial: true, Disjoint: true, Slots: 2, Overlap: prefixOverlap}, holders: 2, wait: "a"},
		{name: "CH-60_the_fix_lane_stays_exempt", task: task(), prs: []OpenPR{holder("a", pathAPI)}, lim: disjoint,
			fix: true, admit: true},
		{name: "CH-60_a_plan_stays_exempt", task: Task{ID: "b", Shape: ShapePlan}, prs: []OpenPR{holder("a", pathAPI)},
			lim: disjoint, admit: true},
		{name: "CH-60_without_disjoint_a_disjoint_task_still_waits", task: task("web/"),
			prs: []OpenPR{holder("a", pathAPI)}, lim: Limits{Active: 2, Parked: 2, Serial: true, Slots: 3,
				Overlap: prefixOverlap}, wait: "a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Admit(c.task, c.prs, c.lim, c.fix)
			if got.Admit != c.admit {
				t.Fatalf("Admit = %+v, want admit %v", got, c.admit)
			}
			if c.admit {
				return
			}
			if !got.Serial || got.Overlap != c.overlap || got.Unscoped != c.unscoped || got.Holders != c.holders ||
				got.Wait.Task != c.wait {
				t.Errorf("Admit = %+v, want serial wait behind %s, overlap %v, unscoped %v, holders %d", got, c.wait,
					c.overlap, c.unscoped, c.holders)
			}
		})
	}
}

// see SCENARIOS CH-60: each refusal names why the task waits, in the reason and in the queue view's waiting lines.
func TestSerialDisjointReasons(t *testing.T) {
	lim := Limits{Active: 1, Parked: 1, Serial: true, Disjoint: true, Slots: 2, Overlap: prefixOverlap}
	cases := []struct {
		name        string
		task        Task
		prs         []OpenPR
		reason      string
		short, text string
	}{
		{"CH-60_overlap", Task{ID: "b", Shape: ShapePR, AllowedPaths: []string{"api/x.go"}},
			[]OpenPR{{Task: "a", Class: ClassActive, Paths: []string{pathAPI}}},
			"waits (serial project: paths overlap a)", "paths overlap a",
			"waits on a: paths overlap a, which holds the serial project"},
		{"CH-60_unscoped", Task{ID: "b", Shape: ShapePR},
			[]OpenPR{{Task: "a", Class: ClassActive, Paths: []string{pathAPI}}},
			"waits (serial project: a is open; a task without allowed_paths runs alone)", "waits on a",
			"waits on a: serial project, a task without allowed_paths runs alone"},
		{"CH-60_full", Task{ID: "b", Shape: ShapePR, AllowedPaths: []string{"web/"}},
			[]OpenPR{{Task: "a", Class: ClassActive, Paths: []string{pathAPI}}, {Task: "c", Class: ClassActive, Paths: []string{pathDocs}}},
			"waits (serial project: 2 tasks hold it, max_parallel reached)", "waits on a",
			"waits on a: serial project, at most 2 disjoint tasks at a time through their merge"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Admit(c.task, c.prs, lim, false).Reason(); got != c.reason {
				t.Errorf("Reason = %q, want %q", got, c.reason)
			}
			v := Evaluate(LivenessInput{Ready: []Task{{ID: c.task.ID, Shape: ShapePR, State: TaskQueued,
				AllowedPaths: c.task.AllowedPaths}}, Open: c.prs, Limits: lim})
			if len(v.Skips) != 1 {
				t.Fatalf("skips = %+v, want one", v.Skips)
			}
			w, ok := WaitingOf(Task{ID: c.task.ID, State: TaskQueued},
				WaitInput{Skips: map[TaskID]Skip{c.task.ID: v.Skips[0]}, ActiveLimit: 1})
			if !ok || w.Kind != WaitActivePR || w.Short != c.short || w.Text != c.text {
				t.Errorf("waiting = %+v, want short %q, text %q", w, c.short, c.text)
			}
		})
	}
}
