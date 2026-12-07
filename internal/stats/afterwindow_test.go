package stats

import (
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

var awT0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// awLog builds a hand-written event log; minutes count from awT0.
type awLog struct{ evs []model.Event }

func (l *awLog) add(min int, typ model.EventType, project string, task model.TaskID, mod func(*model.Event)) {
	e := model.Event{Seq: int64(len(l.evs) + 1), Type: typ, Project: project, TaskID: task,
		At: awT0.Add(time.Duration(min) * time.Minute)}
	if mod != nil {
		mod(&e)
	}
	l.evs = append(l.evs, e)
}

func (l *awLog) created(min int, project string, task model.TaskID) {
	l.add(min, model.EventTaskCreated, project, task, nil)
}

func (l *awLog) state(min int, project string, task model.TaskID, from, to model.TaskState) {
	l.add(min, model.EventTaskState, project, task, func(e *model.Event) { e.From, e.To = from, to })
}

func (l *awLog) green(min int, project string, task model.TaskID) {
	l.add(min, model.EventGateVerdict, project, task, func(e *model.Event) {
		e.Attrs = model.Attrs{model.AttrVerdict: string(model.VerdictGreen)}
	})
}

func (l *awLog) merged(min int, project string, task model.TaskID) {
	l.add(min, model.EventMerged, project, task, nil)
	l.state(min, project, task, model.TaskPostMerge, model.TaskDone)
}

// parent logs a parent task that is gating from minute 1, green at green and merged at merge.
func (l *awLog) parent(project string, task model.TaskID, green, merge int) {
	l.created(0, project, task)
	l.state(0, project, task, model.TaskQueued, model.TaskRunning)
	l.state(1, project, task, model.TaskRunning, model.TaskGating)
	l.green(green, project, task)
	l.merged(merge, project, task)
}

// events is the log in time order with its sequence numbers renumbered, as the store appends it.
func (l *awLog) events() []model.Event {
	out := slices.Clone(l.evs)
	slices.SortStableFunc(out, func(a, b model.Event) int { return a.At.Compare(b.At) })
	for i := range out {
		out[i].Seq = int64(i + 1)
	}
	return out
}

func edge(project string, child, parent model.TaskID) AfterEdge {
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
				l.add(20, model.EventRunStarted, "p", "a", nil)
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
				l.add(20, model.EventReviewResult, "p", "a", func(e *model.Event) {
					e.Attrs = model.Attrs{model.AttrVerdict: string(model.ReviewReady), model.AttrHead: "h2"}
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
				l.state(0, "p", "a", model.TaskQueued, model.TaskRunning)
				l.created(2, "p", "b")
				l.state(30, "p", "a", model.TaskRunning, model.TaskDone)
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
