package model

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var planT0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func ph(h float64) time.Time { return planT0.Add(time.Duration(h * float64(time.Hour))) }

// pt is a quill task created at hour c; ended at hour e when e > 0.
func pt(id string, c float64, st TaskState, e float64, by string) PlanTask {
	t := PlanTask{ID: TaskID(id), Project: crossHome, State: st, SupersededBy: TaskID(by), CreatedAt: ph(c)}
	if e > 0 {
		t.EndedAt = ph(e)
	}
	return t
}

type planSum struct {
	Last             TaskID
	Project          string
	Origin           Origin
	AddedAt, EndedAt time.Time
	End              PlanEnd
	Merged           bool
}

func sumItems(items []PlanItem) []planSum {
	out := make([]planSum, len(items))
	for i, it := range items {
		out[i] = planSum{it.Last.ID, it.Project, it.Origin, it.AddedAt, it.EndedAt, it.End, it.Merged}
	}
	return out
}

func with(t PlanTask, f func(*PlanTask)) PlanTask { f(&t); return t }

// TestPlanItemsSF108: see SCENARIOS SF-108. Replaced tasks fold into one item; the others stay their own.
func TestPlanItemsSF108(t *testing.T) {
	q := func(id string, c float64, e PlanEnd, ended float64) planSum {
		s := planSum{Last: TaskID(id), Project: crossHome, AddedAt: ph(c), End: e}
		if ended > 0 {
			s.EndedAt = ph(ended)
		}
		return s
	}
	merged := with(pt("q3", 3, TaskDone, 5, ""), func(p *PlanTask) { p.Merged = true; p.Origin = OriginFix })
	first := with(pt("q1", 1, TaskCanceled, 2, "q2"), func(p *PlanTask) { p.Origin = OriginPlanned })
	for _, tc := range []struct {
		name  string
		tasks []PlanTask
		want  []planSum
	}{
		{"plain", []PlanTask{pt("q1", 1, TaskRunning, 0, "")}, []planSum{q("q1", 1, PlanOpen, 0)}},
		{"done without a merge", []PlanTask{pt("q1", 1, TaskDone, 3, "")}, []planSum{q("q1", 1, PlanDone, 3)}},
		{"canceled", []PlanTask{pt("q1", 1, TaskCanceled, 2, "")}, []planSum{q("q1", 1, PlanDropped, 2)}},
		{"replaced once", []PlanTask{pt("q1", 1, TaskCanceled, 2, "q2"), pt("q2", 2, TaskRunning, 0, "")},
			[]planSum{q("q2", 1, PlanOpen, 0)}},
		{"a chain of three", []PlanTask{first, pt("q2", 2, TaskCanceled, 3, "q3"), merged},
			[]planSum{{Last: "q3", Project: crossHome, Origin: OriginPlanned, AddedAt: ph(1), EndedAt: ph(5), End: PlanDone, Merged: true}}},
		{"three folded into one", []PlanTask{pt("q1", 1, TaskCanceled, 4, "q4"), pt("q2", 2, TaskCanceled, 4, "q4"),
			pt("q3", 3, TaskCanceled, 4, "q4"), pt("q4", 4, TaskQueued, 0, "")},
			[]planSum{q("q2", 2, PlanDropped, 4), q("q3", 3, PlanDropped, 4), q("q4", 1, PlanOpen, 0)}},
		{"a tie goes by id", []PlanTask{pt("q2", 1, TaskCanceled, 2, "q3"), pt("q1", 1, TaskCanceled, 2, "q3"),
			pt("q3", 2, TaskQueued, 0, "")}, []planSum{q("q2", 1, PlanDropped, 2), q("q3", 1, PlanOpen, 0)}},
		{"a replacement older than what it replaces", []PlanTask{pt("q2", 1, TaskRunning, 0, ""),
			pt("q1", 2, TaskCanceled, 3, "q2")}, []planSum{q("q2", 1, PlanOpen, 0), q("q1", 2, PlanDropped, 3)}},
		{"a replacement in another project", []PlanTask{pt("q1", 1, TaskCanceled, 2, "h1"),
			with(pt("h1", 2, TaskRunning, 0, ""), func(p *PlanTask) { p.Project = crossThird })},
			[]planSum{q("q1", 1, PlanDropped, 2), {Last: "h1", Project: crossThird, AddedAt: ph(2)}}},
		{"a replacement that is missing", []PlanTask{pt("q1", 1, TaskCanceled, 2, "q9")}, []planSum{q("q1", 1, PlanDropped, 2)}},
		{"failed and replaced", []PlanTask{pt("q1", 1, TaskFailed, 0, "q2"), pt("q2", 3, TaskRunning, 0, "")},
			[]planSum{q("q2", 1, PlanOpen, 0)}},
		{"failed and not replaced", []PlanTask{pt("q1", 1, TaskFailed, 0, "")}, []planSum{q("q1", 1, PlanOpen, 0)}},
		{"a done task hands nothing over", []PlanTask{pt("q1", 1, TaskDone, 2, "q2"), pt("q2", 2, TaskRunning, 0, "")},
			[]planSum{q("q1", 1, PlanDone, 2), q("q2", 2, PlanOpen, 0)}},
		{"a cycle", []PlanTask{pt("q1", 1, TaskCanceled, 2, "q2"), pt("q2", 1, TaskCanceled, 2, "q1")},
			[]planSum{q("q1", 1, PlanDropped, 2), q("q2", 1, PlanDropped, 2)}},
		{"unknown creation time", []PlanTask{with(pt("q1", 0, TaskRunning, 0, ""), func(p *PlanTask) { p.CreatedAt = time.Time{} })},
			[]planSum{{Last: "q1", Project: crossHome}}},
	} {
		t.Run("SF-108_items_"+tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, sumItems(PlanItems(tc.tasks))); diff != "" {
				t.Errorf("PlanItems (-want +got):\n%s", diff)
			}
		})
	}
}

// TestPlanCycleEndsSF108: see SCENARIOS SF-108. Two tasks that name each other stay two items; the call returns.
func TestPlanCycleEndsSF108(t *testing.T) {
	items := PlanItems([]PlanTask{pt("q1", 1, TaskFailed, 0, "q2"), pt("q2", 1, TaskFailed, 0, "q1"),
		pt("q3", 1, TaskFailed, 0, "q3")})
	if len(items) != 3 {
		t.Fatalf("SF-108_cycle_ends: %d items, want 3: %+v", len(items), sumItems(items))
	}
	if got := PlanOver(items, Window{From: ph(0), To: ph(9)}); got.OpenEnd != 3 || got.Added != 3 {
		t.Errorf("SF-108_cycle_ends: %+v, want 3 added and 3 open", got)
	}
}

// TestPlanFoldedIntoOneSF108: see SCENARIOS SF-108. Three tasks, one replacement: one item goes on, two are dropped.
func TestPlanFoldedIntoOneSF108(t *testing.T) {
	items := PlanItems([]PlanTask{pt("q1", 1, TaskCanceled, 4, "q4"), pt("q2", 2, TaskCanceled, 4, "q4"),
		pt("q3", 3, TaskCanceled, 4, "q4"), pt("q4", 4, TaskRunning, 0, "")})
	want := PlanWindow{Added: 3, Dropped: 2, OpenEnd: 1, ByOrigin: map[Origin]int{OriginUnknown: 3}}
	if diff := cmp.Diff(want, PlanOver(items, Window{From: ph(0), To: ph(9)})); diff != "" {
		t.Errorf("SF-108_folded_into_one (-want +got):\n%s", diff)
	}
}

// TestPlanRetryAddsNothingSF108: see SCENARIOS SF-108. A failed, retried or reopened task stays one added item.
func TestPlanRetryAddsNothingSF108(t *testing.T) {
	w := Window{From: ph(0), To: ph(9)}
	for _, tc := range []struct {
		name string
		task PlanTask
		want PlanWindow
	}{
		{"still running", pt("q1", 1, TaskRunning, 0, ""), PlanWindow{Added: 1, OpenEnd: 1}},
		{"failed once", pt("q1", 1, TaskFailed, 0, ""), PlanWindow{Added: 1, OpenEnd: 1}},
		{"queued again", pt("q1", 1, TaskQueued, 0, ""), PlanWindow{Added: 1, OpenEnd: 1}},
		{"reopened and done", pt("q1", 1, TaskDone, 6, ""), PlanWindow{Added: 1, Finished: 1}},
	} {
		t.Run("SF-108_retry_adds_nothing_"+tc.name, func(t *testing.T) {
			tc.want.ByOrigin = map[Origin]int{OriginUnknown: 1}
			if diff := cmp.Diff(tc.want, PlanOver(PlanItems([]PlanTask{tc.task}), w)); diff != "" {
				t.Errorf("PlanOver (-want +got):\n%s", diff)
			}
		})
	}
}

// TestPlanWindowEdgesSF108: see SCENARIOS SF-108. Moments count in (From, To]; adjacent windows add up.
func TestPlanWindowEdgesSF108(t *testing.T) {
	items := PlanItems([]PlanTask{
		with(pt("q1", 2, TaskDone, 4, ""), func(p *PlanTask) { p.Merged = true; p.Origin = OriginFix }),
		with(pt("q2", 4, TaskCanceled, 6, ""), func(p *PlanTask) { p.Origin = OriginFollowUp }),
		pt("q3", 5, TaskDone, 3, ""), // ended before its creation: counts at the creation
	})
	at := PlanOver(items, Window{From: ph(2), To: ph(4)})
	if diff := cmp.Diff(PlanWindow{OpenStart: 1, Added: 1, Finished: 1, Merged: 1, OpenEnd: 1,
		ByOrigin: map[Origin]int{OriginFollowUp: 1}}, at); diff != "" {
		t.Errorf("SF-108_window_edges (2h, 4h] (-want +got):\n%s", diff)
	}
	a, b, long := PlanOver(items, Window{From: ph(1), To: ph(5)}), PlanOver(items, Window{From: ph(5), To: ph(7)}),
		PlanOver(items, Window{From: ph(1), To: ph(7)})
	if a.OpenEnd != b.OpenStart || a.Added+b.Added != long.Added || a.Dropped+b.Dropped != long.Dropped ||
		a.Finished+b.Finished != long.Finished || a.Merged+b.Merged != long.Merged || long.OpenEnd != b.OpenEnd {
		t.Errorf("SF-108_window_edges: %+v and %+v do not add up to %+v", a, b, long)
	}
	if long.Added != 3 || long.Finished != 2 || long.Dropped != 1 || long.OpenEnd != 0 {
		t.Errorf("SF-108_window_edges: long window %+v, want 3 added, 2 finished, 1 dropped, 0 open", long)
	}
}

// TestPlanSeriesSF108: see SCENARIOS SF-108. Buckets before the record are not recorded; the one holding now is a part.
func TestPlanSeriesSF108(t *testing.T) {
	items := PlanItems([]PlanTask{pt("q1", 3, TaskRunning, 0, ""), pt("q2", 3.5, TaskDone, 5.25, "")})
	from := PlanRecordedFrom(items)
	if !from.Equal(ph(3)) || !PlanRecordedFrom(nil).IsZero() {
		t.Fatalf("SF-108_series: recorded from %v and %v, want 3h and zero", from, PlanRecordedFrom(nil))
	}
	now := ph(5.5)
	s := Span{Window: Window{From: ph(0), To: now}, Loc: time.UTC, Bucket: BucketHour}
	not := func(h float64) PlanPoint { return PlanPoint{Start: ph(h), End: ph(h + 1)} }
	want := []PlanPoint{not(0), not(1), not(2),
		{Start: ph(3), End: ph(4), Recorded: true, Added: 1, Planned: 2, Open: 2},
		{Start: ph(4), End: ph(5), Recorded: true, Planned: 2, Open: 2},
		{Start: ph(5), End: now, Part: true, Recorded: true, Finished: 1, Planned: 2, Done: 1, Open: 1}}
	if diff := cmp.Diff(want, PlanSeries(items, s, now, from)); diff != "" {
		t.Errorf("SF-108_series_part_and_not_recorded (-want +got):\n%s", diff)
	}
	late := PlanItems([]PlanTask{pt("q3", 4.5, TaskDone, 5.6, "")})
	cut := Span{Window: Window{From: ph(4), To: ph(5.5)}, Loc: time.UTC, Bucket: BucketHour}
	wantCut := []PlanPoint{{Start: ph(4), End: ph(5), Recorded: true, Added: 1, Planned: 1, Open: 1},
		{Start: ph(5), End: ph(5.5), Part: true, Recorded: true, Planned: 1, Open: 1}}
	if diff := cmp.Diff(wantCut, PlanSeries(late, cut, ph(5.75), PlanRecordedFrom(late))); diff != "" {
		t.Errorf("SF-108_series_window_end_cuts_last_bucket (-want +got):\n%s", diff)
	}
}

// openAt counts the items open at t straight from the definition.
func openAt(items []PlanItem, t time.Time) int {
	n := 0
	for _, it := range items {
		end := it.EndedAt
		if end.Before(it.AddedAt) {
			end = it.AddedAt
		}
		if !it.AddedAt.After(t) && (it.End == PlanOpen || end.After(t)) {
			n++
		}
	}
	return n
}

func randomHistory(r *rand.Rand) []PlanTask {
	projects, origins := []string{crossHome, crossThird, "lumen"}, Origins
	states := []TaskState{TaskRunning, TaskFailed, TaskDone, TaskDone, TaskCanceled, TaskCanceled}
	tasks := make([]PlanTask, 40)
	for i := range tasks {
		c := ph(float64(r.IntN(900)) / 10)
		st := states[r.IntN(len(states))]
		p := PlanTask{ID: TaskID(fmt.Sprintf("t%03d", i)), Project: projects[r.IntN(len(projects))], State: st,
			CreatedAt: c, Merged: r.IntN(2) == 0, Origin: origins[r.IntN(len(origins))]}
		if st == TaskDone || st == TaskCanceled {
			p.EndedAt = c.Add(time.Duration(1+r.IntN(900)) * 6 * time.Minute)
		}
		if r.IntN(20) == 0 {
			p.CreatedAt = time.Time{}
		}
		tasks[i] = p
	}
	for i := range tasks {
		if r.IntN(10) < 6 {
			tasks[i].SupersededBy = tasks[r.IntN(len(tasks))].ID
		}
	}
	return tasks
}

// TestPlanOpenIsPlannedMinusDoneSF108: see SCENARIOS SF-108. 200 random histories, checked at every event time.
func TestPlanOpenIsPlannedMinusDoneSF108(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 89))
	for round := range 200 {
		tasks := randomHistory(r)
		items := PlanItems(tasks)
		start := ph(-1)
		times := []time.Time{start, ph(400)}
		for _, it := range items {
			for _, at := range []time.Time{it.AddedAt, it.EndedAt} {
				if !at.IsZero() {
					times = append(times, at)
				}
			}
		}
		for _, at := range times {
			w := Window{From: start, To: at}
			p := PlanOver(items, w)
			if p.OpenEnd != p.OpenStart+p.Added-p.Dropped-p.Finished || p.OpenEnd != openAt(items, at) {
				t.Fatalf("SF-108_open_is_planned_minus_done round %d at %v: %+v, open %d", round, at, p, openAt(items, at))
			}
			byOrigin, sum := 0, PlanWindow{}
			for _, n := range p.ByOrigin {
				byOrigin += n
			}
			for _, proj := range []string{crossHome, crossThird, "lumen"} {
				var mine []PlanItem
				for _, it := range items {
					if it.Project == proj {
						mine = append(mine, it)
					}
				}
				q := PlanOver(mine, w)
				sum = PlanWindow{sum.OpenStart + q.OpenStart, sum.Added + q.Added, sum.Dropped + q.Dropped,
					sum.Finished + q.Finished, sum.Merged + q.Merged, sum.OpenEnd + q.OpenEnd, nil}
			}
			p.ByOrigin = nil
			if byOrigin != p.Added || !cmp.Equal(sum, p) {
				t.Fatalf("SF-108_open_is_planned_minus_done round %d: origins %d, projects %+v, whole %+v", round, byOrigin, sum, p)
			}
		}
		now := ph(48)
		s := Span{Window: Window{From: ph(0), To: now}, Loc: time.UTC, Bucket: BucketHour}
		for _, pp := range PlanSeries(items, s, now, PlanRecordedFrom(items)) {
			if pp.Recorded && pp.Open != openAt(items, pp.End) || pp.Open != pp.Planned-pp.Done {
				t.Fatalf("SF-108_open_is_planned_minus_done round %d: point %+v, open from items %d", round, pp, openAt(items, pp.End))
			}
		}
		done := 0
		for _, tk := range tasks {
			if tk.State == TaskDone {
				done++
			}
		}
		if all := PlanOver(items, Window{From: ph(-1), To: ph(400)}); all.Finished != done {
			t.Fatalf("SF-108_open_is_planned_minus_done round %d: %d finished, want every done task once (%d)", round, all.Finished, done)
		}
	}
}
