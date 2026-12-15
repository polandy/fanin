package model

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var awT0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// awLog builds a hand-written event log; minutes count from awT0.
type awLog struct{ evs []Event }

func (l *awLog) add(min int, typ EventType, project string, task TaskID, mod func(*Event)) {
	e := Event{Seq: int64(len(l.evs) + 1), Type: typ, Project: project, TaskID: task,
		At: awT0.Add(time.Duration(min) * time.Minute)}
	if mod != nil {
		mod(&e)
	}
	l.evs = append(l.evs, e)
}

func (l *awLog) created(min int, project string, task TaskID) {
	l.add(min, EventTaskCreated, project, task, nil)
}

func (l *awLog) state(min int, project string, task TaskID, from, to TaskState) {
	l.add(min, EventTaskState, project, task, func(e *Event) { e.From, e.To = from, to })
}

func (l *awLog) green(min int, project string, task TaskID) {
	l.add(min, EventGateVerdict, project, task, func(e *Event) {
		e.Attrs = Attrs{AttrVerdict: string(VerdictGreen)}
	})
}

func (l *awLog) merged(min int, project string, task TaskID) {
	l.add(min, EventMerged, project, task, nil)
	l.state(min, project, task, TaskPostMerge, TaskDone)
}

// parent logs a parent task that is gating from minute 1, green at green and merged at merge.
func (l *awLog) parent(project string, task TaskID, green, merge int) {
	l.created(0, project, task)
	l.state(0, project, task, TaskQueued, TaskRunning)
	l.state(1, project, task, TaskRunning, TaskGating)
	l.green(green, project, task)
	l.merged(merge, project, task)
}

// events is the log in time order with its sequence numbers renumbered, as the store appends it.
func (l *awLog) events() []Event {
	out := slices.Clone(l.evs)
	slices.SortStableFunc(out, func(a, b Event) int { return a.At.Compare(b.At) })
	for i := range out {
		out[i].Seq = int64(i + 1)
	}
	return out
}

func edge(project string, child, parent TaskID) AfterEdge {
	return AfterEdge{Project: project, Child: child, Parent: parent}
}

// TestAfterWindowsSF42 covers SCENARIOS SF-42.
func TestAfterWindowsSF42(t *testing.T) {
	tests := []struct {
		name  string
		build func(l *awLog)
		edges []AfterEdge
		limit int
		want  []AfterEdgeRow
		sum   AfterWindowSum
	}{
		{
			name: "SF-42_edge_with_a_window",
			build: func(l *awLog) {
				l.parent("p", "a", 10, 40)
				l.created(2, "p", "b")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
			want: []AfterEdgeRow{{Project: "p", Child: "b", Parent: "a", Status: AfterEdgeMerged, GreenAt: awT0.Add(10 * time.Minute),
				MergedAt: awT0.Add(40 * time.Minute), WindowSeconds: 1800}},
			sum: AfterWindowSum{Project: "p", Edges: 1, Windows: 1, GrossSeconds: 1800, UncoveredSeconds: 1800,
				UnchangedGrossSeconds: 1800, UnchangedUncoveredSeconds: 1800},
		},
		{
			name: "SF-42_parent_head_changed_after_green",
			build: func(l *awLog) {
				l.parent("p", "a", 10, 40)
				l.add(20, EventRunStarted, "p", "a", nil)
				l.created(2, "p", "b")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
			want: []AfterEdgeRow{{Project: "p", Child: "b", Parent: "a", Status: AfterEdgeMerged, GreenAt: awT0.Add(10 * time.Minute),
				MergedAt: awT0.Add(40 * time.Minute), WindowSeconds: 1800, HeadChanged: true}},
			sum: AfterWindowSum{Project: "p", Edges: 1, Windows: 1, GrossSeconds: 1800, UncoveredSeconds: 1800},
		},
		{
			name: "SF-42_new_review_after_green_changes_the_head",
			build: func(l *awLog) {
				l.parent("p", "a", 10, 40)
				l.add(20, EventReviewResult, "p", "a", func(e *Event) {
					e.Attrs = Attrs{AttrVerdict: string(ReviewReady), AttrHead: "h2"}
				})
				l.created(2, "p", "b")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
			want: []AfterEdgeRow{{Project: "p", Child: "b", Parent: "a", Status: AfterEdgeMerged, GreenAt: awT0.Add(10 * time.Minute),
				MergedAt: awT0.Add(40 * time.Minute), WindowSeconds: 1800, HeadChanged: true}},
			sum: AfterWindowSum{Project: "p", Edges: 1, Windows: 1, GrossSeconds: 1800, UncoveredSeconds: 1800},
		},
		{
			name: "SF-42_other_ready_task_covers_part_of_the_window",
			build: func(l *awLog) {
				l.parent("p", "a", 10, 40)
				l.created(2, "p", "b")
				l.created(25, "p", "x")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
			want: []AfterEdgeRow{{Project: "p", Child: "b", Parent: "a", Status: AfterEdgeMerged, GreenAt: awT0.Add(10 * time.Minute),
				MergedAt: awT0.Add(40 * time.Minute), WindowSeconds: 1800, CoveredSeconds: 900, OtherReady: true}},
			sum: AfterWindowSum{Project: "p", Edges: 1, Windows: 1, GrossSeconds: 1800, UncoveredSeconds: 900,
				UnchangedGrossSeconds: 1800, UnchangedUncoveredSeconds: 900},
		},
		{
			name: "SF-42_queued_task_waiting_on_an_open_task_is_not_ready",
			build: func(l *awLog) {
				l.parent("p", "a", 10, 40)
				l.created(2, "p", "b")
				l.created(3, "p", "c")
			},
			edges: []AfterEdge{edge("p", "b", "a"), edge("p", "c", "a")},
			limit: 1,
			want: []AfterEdgeRow{
				{Project: "p", Child: "b", Parent: "a", Status: AfterEdgeMerged, GreenAt: awT0.Add(10 * time.Minute),
					MergedAt: awT0.Add(40 * time.Minute), WindowSeconds: 1800},
				{Project: "p", Child: "c", Parent: "a", Status: AfterEdgeMerged, GreenAt: awT0.Add(10 * time.Minute),
					MergedAt: awT0.Add(40 * time.Minute), WindowSeconds: 1800},
			},
			sum: AfterWindowSum{Project: "p", Edges: 2, Windows: 2, GrossSeconds: 3600, UncoveredSeconds: 3600,
				UnchangedGrossSeconds: 3600, UnchangedUncoveredSeconds: 3600},
		},
		{
			name: "SF-42_free_pr_lane_covers_the_window",
			build: func(l *awLog) {
				l.parent("p", "a", 10, 40)
				l.created(2, "p", "b")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 2,
			want: []AfterEdgeRow{{Project: "p", Child: "b", Parent: "a", Status: AfterEdgeMerged, GreenAt: awT0.Add(10 * time.Minute),
				MergedAt: awT0.Add(40 * time.Minute), WindowSeconds: 1800, CoveredSeconds: 1800, LaneFree: true}},
			sum: AfterWindowSum{Project: "p", Edges: 1, Windows: 1, GrossSeconds: 1800, UnchangedGrossSeconds: 1800},
		},
		{
			name: "SF-42_multi_parent_child_reports_one_row_per_parent",
			build: func(l *awLog) {
				l.parent("p", "a1", 10, 40)
				l.parent("p", "a2", 20, 30)
				l.created(2, "p", "b")
			},
			edges: []AfterEdge{edge("p", "b", "a1"), edge("p", "b", "a2")},
			limit: 3,
			want: []AfterEdgeRow{
				{Project: "p", Child: "b", Parent: "a1", Status: AfterEdgeMerged, GreenAt: awT0.Add(10 * time.Minute),
					MergedAt: awT0.Add(40 * time.Minute), WindowSeconds: 1800, CoveredSeconds: 1800, LaneFree: true},
				{Project: "p", Child: "b", Parent: "a2", Status: AfterEdgeMerged, GreenAt: awT0.Add(20 * time.Minute),
					MergedAt: awT0.Add(30 * time.Minute), WindowSeconds: 600, CoveredSeconds: 600, LaneFree: true},
			},
			sum: AfterWindowSum{Project: "p", Edges: 2, Windows: 2, GrossSeconds: 2400, UnchangedGrossSeconds: 2400},
		},
		{
			name: "SF-42_parent_merged_outside_fanin_has_no_window",
			build: func(l *awLog) {
				l.created(0, "p", "a")
				l.state(0, "p", "a", TaskQueued, TaskRunning)
				l.created(2, "p", "b")
				l.state(30, "p", "a", TaskRunning, TaskDone)
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
			want: []AfterEdgeRow{{Project: "p", Child: "b", Parent: "a", Status: AfterEdgeOutside,
				MergedAt: awT0.Add(30 * time.Minute)}},
			sum: AfterWindowSum{Project: "p", Edges: 1},
		},
		{
			name: "SF-42_parent_merged_before_the_child_existed_is_no_edge",
			build: func(l *awLog) {
				l.parent("p", "a", 10, 40)
				l.created(50, "p", "b")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
		},
		{
			name: "SF-42_parent_still_open_is_no_edge",
			build: func(l *awLog) {
				l.created(0, "p", "a")
				l.created(2, "p", "b")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
		},
		{
			name: "SF-42_merged_without_a_green_verdict_has_no_window",
			build: func(l *awLog) {
				l.created(0, "p", "a")
				l.created(2, "p", "b")
				l.merged(30, "p", "a")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
			want: []AfterEdgeRow{{Project: "p", Child: "b", Parent: "a", Status: AfterEdgeNoGreen,
				MergedAt: awT0.Add(30 * time.Minute)}},
			sum: AfterWindowSum{Project: "p", Edges: 1},
		},
		{
			name: "SF-42_merge_before_since_is_left_out",
			build: func(l *awLog) {
				l.parent("p", "a", 10, 40)
				l.created(2, "p", "b")
			},
			edges: []AfterEdge{edge("p", "b", "a")},
			limit: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var l awLog
			tt.build(&l)
			since := awT0
			if tt.name == "SF-42_merge_before_since_is_left_out" {
				since = awT0.Add(time.Hour)
			}
			rows, sums := AfterWindows(AfterWindowInput{Since: since, Edges: tt.edges, Events: l.events(),
				ActiveLimit: map[string]int{"p": tt.limit}})
			if d := cmp.Diff(tt.want, rows); d != "" {
				t.Errorf("rows (-want +got):\n%s", d)
			}
			var want []AfterWindowSum
			if len(tt.want) > 0 {
				want = []AfterWindowSum{tt.sum}
			}
			if d := cmp.Diff(want, sums); d != "" {
				t.Errorf("sums (-want +got):\n%s", d)
			}
		})
	}
}

func TestParseSinceSF42(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want time.Duration
		bad  bool
	}{
		{in: "", want: DefaultAfterSince},
		{in: "14d", want: 14 * 24 * time.Hour},
		{in: "36h", want: 36 * time.Hour},
		{in: "1hd", bad: true},
		{in: "1dh", bad: true},
		{in: "2dd", bad: true},
		{in: "3hh", bad: true},
		{in: "d", bad: true},
		{in: "0d", bad: true},
	} {
		t.Run("SF-42_"+tc.in, func(t *testing.T) {
			got, err := ParseSince(tc.in)
			if tc.bad {
				if !errors.Is(err, ErrBadSince) {
					t.Fatalf("ParseSince(%q) err = %v, want ErrBadSince", tc.in, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("ParseSince(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
			}
		})
	}
}
