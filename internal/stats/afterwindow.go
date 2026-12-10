package stats

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// DefaultAfterSince is how far back the after-window report looks when the caller names no span.
const DefaultAfterSince = 14 * 24 * time.Hour

// ErrBadSince is a since span the after-window report cannot read.
var ErrBadSince = errors.New("stats: bad since span")

// ParseSince reads the span of the after-window report: a whole number of days ("14d") or hours ("36h"); empty is 14d.
func ParseSince(s string) (time.Duration, error) {
	if s == "" {
		return DefaultAfterSince, nil
	}
	unit := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour}[s[len(s)-1:]]
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(s, "d"), "h"))
	if unit == 0 || err != nil || n <= 0 {
		return 0, fmt.Errorf("%w %q; use a positive number of days or hours such as 14d or 36h", ErrBadSince, s)
	}
	return time.Duration(n) * unit, nil
}

// AfterEdgeStatus says how the parent of an after-edge ended.
type AfterEdgeStatus string

// The statuses of an after-edge row.
const (
	// AfterEdgeMerged is a parent fanin merged after a green gate verdict.
	AfterEdgeMerged AfterEdgeStatus = "merged"
	// AfterEdgeOutside is a parent that ended done with no merged event: it was merged outside fanin.
	AfterEdgeOutside AfterEdgeStatus = "outside"
	// AfterEdgeNoGreen is a parent fanin merged with no green gate verdict before the merge.
	AfterEdgeNoGreen AfterEdgeStatus = "no_green"
)

// AfterEdge is one after-edge: Child waits for Parent.
type AfterEdge struct {
	Project string
	Child   model.TaskID
	Parent  model.TaskID
}

// AfterWindowInput is what AfterWindows reads: every after-edge of the projects, their events in append order and
// each project's active PR limit (zero reads as the default).
type AfterWindowInput struct {
	// Since leaves out the edges whose parent merged before it.
	Since       time.Time
	Edges       []AfterEdge
	Events      []model.Event
	ActiveLimit map[string]int
}

// AfterEdgeRow is the overlap window of one after-edge: from the parent's first green gate verdict to its merge.
type AfterEdgeRow struct {
	Project  string
	Child    model.TaskID
	Parent   model.TaskID
	Status   AfterEdgeStatus
	GreenAt  time.Time
	MergedAt time.Time
	// WindowSeconds is the time from GreenAt to MergedAt; 0 unless Status is merged.
	WindowSeconds int64
	// CoveredSeconds is the part of the window in which another task was ready or a PR lane was free.
	CoveredSeconds int64
	// HeadChanged is set when the parent's head moved after the green verdict.
	HeadChanged bool
	// OtherReady and LaneFree say whether another ready task or a free PR lane existed at some time in the window.
	OtherReady bool
	LaneFree   bool
}

// AfterWindowSum adds up the edges of a project.
type AfterWindowSum struct {
	Project string
	// Edges counts every row; Windows those with a window.
	Edges   int
	Windows int
	// GrossSeconds is the sum of the windows, UncoveredSeconds the part no other ready work covered.
	GrossSeconds     int64
	UncoveredSeconds int64
	// The same two sums over the parents whose head did not change after the green verdict.
	UnchangedGrossSeconds     int64
	UnchangedUncoveredSeconds int64
}

// taskLog is what the event log says about one task.
type taskLog struct {
	created   time.Time
	initial   model.TaskState
	merged    *model.Event
	doneAt    time.Time
	events    []model.Event
	hasCreate bool
}

// AfterWindows computes the overlap window of every after-edge whose parent ended after the child existed, and the
// sums per project, from the event log alone (SCENARIOS SF-42). Rows keep the order of the edges.
func AfterWindows(in AfterWindowInput) ([]AfterEdgeRow, []AfterWindowSum) {
	tasks := map[model.TaskID]*taskLog{}
	byProject := map[string][]model.Event{}
	log := func(id model.TaskID) *taskLog {
		if tasks[id] == nil {
			tasks[id] = &taskLog{initial: model.TaskQueued}
		}
		return tasks[id]
	}
	seenState := map[model.TaskID]bool{}
	for _, ev := range in.Events {
		if ev.TaskID == "" {
			continue
		}
		byProject[ev.Project] = append(byProject[ev.Project], ev)
		tl := log(ev.TaskID)
		tl.events = append(tl.events, ev)
		switch ev.Type {
		case model.EventTaskCreated:
			tl.created, tl.hasCreate = ev.At, true
		case model.EventTaskState:
			if !seenState[ev.TaskID] {
				seenState[ev.TaskID] = true
				tl.initial = ev.From
			}
			if ev.To == model.TaskDone && tl.doneAt.IsZero() {
				tl.doneAt = ev.At
			}
		case model.EventMerged:
			if tl.merged == nil {
				e := ev
				tl.merged = &e
			}
		}
	}
	parents := map[model.TaskID][]model.TaskID{}
	for _, e := range in.Edges {
		parents[e.Child] = append(parents[e.Child], e.Parent)
	}
	var rows []AfterEdgeRow
	for _, e := range in.Edges {
		if row, ok := afterRow(e, tasks, byProject[e.Project], parents, in); ok {
			rows = append(rows, row)
		}
	}
	return rows, sumAfterRows(rows)
}

// afterRow computes the row of e; false when the parent did not end after the child existed or before Since.
func afterRow(e AfterEdge, tasks map[model.TaskID]*taskLog, evs []model.Event, parents map[model.TaskID][]model.TaskID,
	in AfterWindowInput) (AfterEdgeRow, bool) {
	child, parent := tasks[e.Child], tasks[e.Parent]
	if child == nil || parent == nil || !child.hasCreate {
		return AfterEdgeRow{}, false
	}
	row := AfterEdgeRow{Project: e.Project, Child: e.Child, Parent: e.Parent}
	switch {
	case parent.merged != nil:
		row.MergedAt = parent.merged.At
	case !parent.doneAt.IsZero():
		row.MergedAt, row.Status = parent.doneAt, AfterEdgeOutside
	default:
		return AfterEdgeRow{}, false
	}
	if !row.MergedAt.After(child.created) || row.MergedAt.Before(in.Since) {
		return AfterEdgeRow{}, false
	}
	if parent.merged == nil {
		return row, true
	}
	green := firstGreen(parent.events, parent.merged.Seq)
	if green == nil {
		row.Status = AfterEdgeNoGreen
		return row, true
	}
	row.Status, row.GreenAt = AfterEdgeMerged, green.At
	row.WindowSeconds = int64(row.MergedAt.Sub(row.GreenAt) / time.Second)
	row.HeadChanged = headChanged(parent.events, green.Seq, *parent.merged)
	limit := cmp.Or(in.ActiveLimit[e.Project], model.DefaultMaxActivePRs)
	cov := coverWindow(evs, e, row.GreenAt, row.MergedAt, limit, parents)
	row.CoveredSeconds, row.OtherReady, row.LaneFree = cov.seconds, cov.otherReady, cov.laneFree
	return row, true
}

// firstGreen is the first green gate verdict of a task before the event with sequence number before.
func firstGreen(evs []model.Event, before int64) *model.Event {
	for i := range evs {
		ev := evs[i]
		if ev.Seq >= before {
			return nil
		}
		if ev.Type == model.EventGateVerdict && ev.Attrs[model.AttrVerdict] == string(model.VerdictGreen) {
			return &ev
		}
	}
	return nil
}

// headChanged says whether the parent's head moved between its green verdict and its merge: a new run, a red verdict
// or a new review after the verdict, or a merged head that differs from the head last reviewed before it.
func headChanged(evs []model.Event, greenSeq int64, merged model.Event) bool {
	var reviewed string
	for _, ev := range evs {
		switch {
		case ev.Seq >= merged.Seq:
		case ev.Seq < greenSeq:
			if ev.Type == model.EventReviewResult {
				reviewed = ev.Attrs[model.AttrHead]
			}
			continue
		case ev.Type == model.EventRunStarted, ev.Type == model.EventReviewResult,
			ev.Type == model.EventGateVerdict && ev.Attrs[model.AttrVerdict] == string(model.VerdictRed):
			return true
		}
	}
	head := merged.Attrs[model.AttrHead]
	return reviewed != "" && head != "" && reviewed != head
}

type coverage struct {
	seconds    int64
	otherReady bool
	laneFree   bool
}

// coverWindow replays the project's events and adds up the time inside (from, to) in which a task other than the edge's
// two was ready or fewer tasks than limit held a PR lane.
func coverWindow(evs []model.Event, e AfterEdge, from, to time.Time, limit int,
	parents map[model.TaskID][]model.TaskID) coverage {
	state := map[model.TaskID]model.TaskState{}
	initial := map[model.TaskID]model.TaskState{}
	for _, ev := range evs {
		if ev.Type == model.EventTaskState {
			if _, ok := initial[ev.TaskID]; !ok {
				initial[ev.TaskID] = ev.From
			}
		}
	}
	var out coverage
	segStart := time.Time{}
	flush := func(until time.Time) {
		lo, hi := later(segStart, from), earlier(until, to)
		if !hi.After(lo) {
			return
		}
		ready, free := readyOther(state, e, parents), laneOpen(state, limit)
		out.otherReady, out.laneFree = out.otherReady || ready, out.laneFree || free
		if ready || free {
			out.seconds += int64(hi.Sub(lo) / time.Second)
		}
	}
	for _, ev := range evs {
		flush(ev.At)
		segStart = ev.At
		switch ev.Type {
		case model.EventTaskCreated:
			st, ok := initial[ev.TaskID]
			if !ok {
				st = model.TaskQueued
			}
			state[ev.TaskID] = st
		case model.EventTaskState:
			state[ev.TaskID] = ev.To
		}
	}
	flush(to)
	return out
}

// readyOther says whether a queued task besides the edge's two has every task it waits for done.
func readyOther(state map[model.TaskID]model.TaskState, e AfterEdge, parents map[model.TaskID][]model.TaskID) bool {
	for id, st := range state {
		if st != model.TaskQueued || id == e.Child || id == e.Parent {
			continue
		}
		free := true
		for _, p := range parents[id] {
			free = free && state[p] == model.TaskDone
		}
		if free {
			return true
		}
	}
	return false
}

// laneOpen says whether fewer tasks than limit are running or gating.
func laneOpen(state map[model.TaskID]model.TaskState, limit int) bool {
	active := 0
	for _, st := range state {
		if st == model.TaskRunning || st == model.TaskGating {
			active++
		}
	}
	return active < limit
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// sumAfterRows adds the rows up per project, in project name order.
func sumAfterRows(rows []AfterEdgeRow) []AfterWindowSum {
	byProject := map[string]*AfterWindowSum{}
	for _, r := range rows {
		s := byProject[r.Project]
		if s == nil {
			s = &AfterWindowSum{Project: r.Project}
			byProject[r.Project] = s
		}
		s.Edges++
		if r.Status != AfterEdgeMerged {
			continue
		}
		s.Windows++
		s.GrossSeconds += r.WindowSeconds
		s.UncoveredSeconds += r.WindowSeconds - r.CoveredSeconds
		if !r.HeadChanged {
			s.UnchangedGrossSeconds += r.WindowSeconds
			s.UnchangedUncoveredSeconds += r.WindowSeconds - r.CoveredSeconds
		}
	}
	var out []AfterWindowSum
	for _, s := range byProject {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b AfterWindowSum) int { return cmp.Compare(a.Project, b.Project) })
	return out
}
