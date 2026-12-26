package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// see SCENARIOS WD-38
func TestBlocking(t *testing.T) {
	const web = "web"
	lanes := Limits{Serial: true, Lanes: []string{"core", web}, DefaultLane: "core"}
	disjoint := Limits{Serial: true, Disjoint: true, Slots: 2,
		Overlap: func(a, b []string) bool { return a[0] == b[0] }}
	paths := func(p string) []string { return []string{p} }
	cases := []struct {
		name   string
		task   Task
		prs    []OpenPR
		limits Limits
		want   []TaskID
	}{
		{name: "admitted", task: Task{ID: "t"}, limits: Limits{Serial: true}},
		{name: "plain serial", task: Task{ID: "t"}, limits: Limits{Serial: true},
			prs:  []OpenPR{{Task: "a", Class: ClassActive}, {Task: "b", Class: ClassParked}},
			want: []TaskID{"a", "b"}},
		{name: "parked ceiling", task: Task{ID: "t"}, limits: Limits{Active: 1},
			prs: []OpenPR{{Task: "a", Class: ClassParked, Unpark: UnparkOwner}}},
		{name: "active limit", task: Task{ID: "t"}, limits: Limits{Active: 1, Parked: 2},
			prs:  []OpenPR{{Task: "a", Class: ClassParked}, {Task: "b", Class: ClassActive}},
			want: []TaskID{"b"}},
		{name: "own lane", task: Task{ID: "t", Lane: web}, limits: lanes,
			prs:  []OpenPR{{Task: "a"}, {Task: "b", Lane: web}, {Task: "c", Lane: web, FixLane: true}},
			want: []TaskID{"b"}},
		{name: "resumed in its lane", task: Task{ID: "t"}, limits: lanes,
			prs:  []OpenPR{{Task: "t"}, {Task: "a", Queued: true}, {Task: "b"}, {Task: "c", Lane: web}},
			want: []TaskID{"b"}},
		{name: "overlapping paths", task: Task{ID: "t", AllowedPaths: paths("a")}, limits: disjoint,
			prs:  []OpenPR{{Task: "x", Paths: paths("b")}, {Task: "y", Paths: paths("a")}, {Task: "z"}},
			want: []TaskID{"y", "z"}},
		{name: "slots full", task: Task{ID: "t", AllowedPaths: paths("c")}, limits: disjoint,
			prs:  []OpenPR{{Task: "x", Paths: paths("a")}, {Task: "y", Paths: paths("b")}},
			want: []TaskID{"x", "y"}},
		{name: "unscoped", task: Task{ID: "t"}, limits: disjoint,
			prs: []OpenPR{{Task: "x", Paths: paths("a")}}, want: []TaskID{"x"}},
	}
	for _, c := range cases {
		t.Run("WD-38_"+c.name, func(t *testing.T) {
			var got []TaskID
			for _, o := range Blocking(c.task, c.prs, c.limits) {
				got = append(got, o.Task)
			}
			if d := cmp.Diff(c.want, got); d != "" {
				t.Errorf("Blocking (-want +got):\n%s", d)
			}
		})
	}
}
