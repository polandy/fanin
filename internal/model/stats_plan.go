package model

import (
	"cmp"
	"slices"
	"time"
)

// PlanTask is what the plan reads of one task (SCENARIOS SF-108). EndedAt is zero unless State is done or canceled.
type PlanTask struct {
	ID             TaskID
	Project, Title string
	State          TaskState
	SupersededBy   TaskID
	CreatedAt      time.Time
	EndedAt        time.Time
	Merged         bool
	Origin         Origin
}

// PlanEnd is how an item of the plan ended.
type PlanEnd string

// The ends of an item: still open, done (merged or finished without a PR) or dropped (canceled, nothing took over).
const (
	PlanOpen    PlanEnd = ""
	PlanDone    PlanEnd = "done"
	PlanDropped PlanEnd = "dropped"
)

// PlanItem is one piece of planned work: a task and the chain of tasks that replaced it.
type PlanItem struct {
	Project string
	Origin  Origin
	AddedAt time.Time
	EndedAt time.Time
	End     PlanEnd
	Merged  bool
	Last    PlanTask
}

// PlanWindow is the plan over a window: open at its start, what moved in (From, To] and open at its end.
type PlanWindow struct {
	OpenStart, Added, Dropped, Finished, Merged, OpenEnd int
	ByOrigin                                             map[Origin]int
}

// PlanPoint is one bucket of the plan's series; Planned and Done count from the first recorded bucket.
type PlanPoint struct {
	Start, End                                    time.Time
	Part, Recorded                                bool
	Added, Dropped, Finished, Planned, Done, Open int
}

// PlanItems folds replaced tasks into one item each; every other task is its own item, in input order of the last task.
func PlanItems(tasks []PlanTask) []PlanItem {
	byID := make(map[TaskID]PlanTask, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	next, prev := planHandOvers(tasks, byID)
	var items []PlanItem
	for _, last := range tasks {
		if next[last.ID] != "" {
			continue
		}
		first := last
		for p := prev[first.ID]; p != ""; p = prev[first.ID] {
			first = byID[p]
		}
		items = append(items, planItem(first, last))
	}
	return items
}

// planHandOvers links each old task to its replacement (next) and back (prev), earliest created first.
func planHandOvers(tasks []PlanTask, byID map[TaskID]PlanTask) (next, prev map[TaskID]TaskID) {
	order := slices.Clone(tasks)
	slices.SortStableFunc(order, func(a, b PlanTask) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	next, prev = map[TaskID]TaskID{}, map[TaskID]TaskID{}
	for _, o := range order {
		n, ok := byID[o.SupersededBy]
		if ok && o.handsOverTo(n) && prev[n.ID] == "" {
			next[o.ID], prev[n.ID] = n.ID, o.ID
		}
	}
	var onCycle []TaskID
	for id := range next {
		at, seen := id, map[TaskID]bool{}
		for !seen[at] && next[at] != "" {
			seen[at], at = true, next[at]
		}
		if at == id {
			onCycle = append(onCycle, id)
		}
	}
	for _, id := range onCycle { // a task whose walk comes back to it hands nothing over
		delete(prev, next[id])
		delete(next, id)
	}
	return next, prev
}

func (t PlanTask) handsOverTo(n PlanTask) bool {
	return (t.State == TaskCanceled || t.State == TaskFailed) && n.Project == t.Project && !n.CreatedAt.Before(t.CreatedAt)
}

func planItem(first, last PlanTask) PlanItem {
	it := PlanItem{Project: first.Project, Origin: first.Origin, AddedAt: first.CreatedAt, Merged: last.Merged, Last: last}
	switch last.State {
	case TaskDone:
		it.End, it.EndedAt = PlanDone, last.EndedAt
	case TaskCanceled:
		it.End, it.EndedAt = PlanDropped, last.EndedAt
	}
	return it
}

// endAt is the moment the item ended; an end before its addition counts at the addition.
func (it PlanItem) endAt() time.Time { return maxTime(it.EndedAt, it.AddedAt) }

// openAt reports whether the item is open at t; a zero AddedAt is before every moment.
func (it PlanItem) openAt(t time.Time) bool {
	return !it.AddedAt.After(t) && (it.End == PlanOpen || it.endAt().After(t))
}

func planOpenAt(items []PlanItem, t time.Time) int {
	n := 0
	for _, it := range items {
		if it.openAt(t) {
			n++
		}
	}
	return n
}

// PlanOver counts the plan over w: moments in (From, To], as Window.Contains does; ByOrigin splits Added.
func PlanOver(items []PlanItem, w Window) PlanWindow {
	p := PlanWindow{OpenStart: planOpenAt(items, w.From), OpenEnd: planOpenAt(items, w.To), ByOrigin: map[Origin]int{}}
	for _, it := range items {
		if !it.AddedAt.IsZero() && w.Contains(it.AddedAt) {
			p.Added++
			p.ByOrigin[it.Origin]++
		}
		if it.End == PlanOpen || !w.Contains(it.endAt()) {
			continue
		}
		if it.End == PlanDropped {
			p.Dropped++
			continue
		}
		p.Finished++
		if it.Merged {
			p.Merged++
		}
	}
	return p
}

// PlanSeries is one point per bucket of s, cut at the window end; the bucket that holds now ends at now at the
// latest, and one that ends at or before recordedFrom is not recorded and stays zero.
func PlanSeries(items []PlanItem, s Span, now, recordedFrom time.Time) []PlanPoint {
	var out []PlanPoint
	planned, done := 0, 0
	started := false
	for _, b := range s.Buckets() {
		next := s.Bucket.next(b, s.loc())
		p := PlanPoint{Start: b, End: minTime(minTime(next, s.Window.To), maxTime(now, b)), Part: now.Before(next)}
		if p.End.After(recordedFrom) {
			if !started {
				planned, started = planOpenAt(items, b), true
			}
			c := PlanOver(items, Window{From: p.Start, To: p.End})
			planned += c.Added - c.Dropped
			done += c.Finished
			p.Recorded, p.Added, p.Dropped, p.Finished = true, c.Added, c.Dropped, c.Finished
			p.Planned, p.Done, p.Open = planned, done, planned-done
		}
		out = append(out, p)
	}
	return out
}

// PlanRecordedFrom is the earliest AddedAt that is not zero; zero without one.
func PlanRecordedFrom(items []PlanItem) time.Time {
	var from time.Time
	for _, it := range items {
		if !it.AddedAt.IsZero() && (from.IsZero() || it.AddedAt.Before(from)) {
			from = it.AddedAt
		}
	}
	return from
}
