package hostload

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS LD-17: the owner reads the measure, its value and the limit.
func TestLD17VerdictWords(t *testing.T) {
	for want, v := range map[string]Verdict{
		"6 of 6 workers":                          {Measure: model.HostMeasureWorkers, Value: 6, Limit: 6, Unit: UnitWorkers},
		"load 1.4 per core, limit 1.0":            {Measure: model.HostMeasureLoad, Value: 1.4, Limit: 1, Unit: UnitPerCore},
		"2 GiB memory left, limit 4 GiB":          {Measure: model.HostMeasureMemory, Value: 2 * gib, Limit: 4 * gib, Unit: UnitBytes},
		"2.5 % memory left, limit 10 %":           {Measure: model.HostMeasureMemory, Value: 2.5, Limit: 10, Unit: UnitPercent},
		"memory pressure " + string(PressureWarn): {Measure: model.HostMeasureMemory, Value: PressureLevelWarn, Unit: UnitPressure},
		"8 GiB free on /srv/work, limit 10 GiB":   {Measure: model.HostMeasureDisk, Path: testDisk, Value: 8 * gib, Limit: 10 * gib, Unit: UnitBytes},
		"3 % disk free, limit 5 %":                {Measure: model.HostMeasureDisk, Value: 3, Limit: 5, Unit: UnitPercent},
		"swap 12 MiB/s, limit 10 MiB/s":           {Measure: model.HostMeasureSwap, Value: 12 * mib, Limit: 10 * mib, Unit: UnitRate},
		"reading 95, limit 90":                    {Measure: model.HostMeasureReading, Value: 95, Limit: 90, Unit: UnitSeconds},
		"no reading yet":                          {Measure: model.HostMeasureReading, Reason: "no reading yet"},
	} {
		if got := v.Words(); got != want {
			t.Errorf("Words(%+v) = %q, want %q", v, got, want)
		}
	}
}

// see SCENARIOS LD-17: with no room anywhere the lowest charged load is chosen among the hosts with a reading.
func TestLD17LeastLoaded(t *testing.T) {
	at := func(load float64, workers int) Load {
		h := newHost()
		h.read(idle(perCore(load)))
		h.Workers = workers
		return h.Load
	}
	now := newHost().clk.Now().Add(ProbeInterval)
	unread := newHost().Load
	var got []int
	for _, hosts := range [][]Load{{at(2.5, 1), at(1.8, 9)}, {at(1.85, 3), at(1.8, 9)}, {at(1.8, 2), at(1.8, 2)},
		{unread, at(3, 1)}, {unread, unread}, nil} {
		got = append(got, LeastLoaded(hosts, now))
	}
	if d := cmp.Diff([]int{1, 0, 0, 1, -1, -1}, got); d != "" {
		t.Errorf("least loaded (-want +got):\n%s", d)
	}
}

// waitOf is the wait model.WaitingOf gives queued task t-2 of project a after task root, whose state is in in.
func waitOf(t *testing.T, root model.TaskID, in model.WaitInput) *model.Waiting {
	t.Helper()
	w, ok := model.WaitingOf(model.Task{ID: "t-2", Project: "a", State: model.TaskQueued, After: []model.TaskID{root}}, in)
	if !ok {
		t.Fatal("t-2 has no wait")
	}
	return &w
}

// see SCENARIOS LD-22: the sentence names the free places, the waiting work, the root and what the root does in the
// words of its wait.
func TestLD22IdleSentence(t *testing.T) {
	running := waitOf(t, rootT1, model.WaitInput{Open: map[model.TaskID]model.Task{rootT1: {ID: rootT1, State: model.TaskRunning}}})
	foreign := waitOf(t, rootB, model.WaitInput{Foreign: map[model.TaskID]model.ForeignTask{
		rootB: {Project: "b", State: model.TaskFailed}}})
	started := waitOf(t, rootT1, model.WaitInput{Open: map[model.TaskID]model.Task{rootT1: {ID: rootT1, State: model.TaskQueued}}})
	circle := &model.Waiting{Kind: model.WaitPredecessor, Root: rootT1, Text: "waits in a circle: t-1 -> t-2"}
	paused := &model.Waiting{Kind: model.WaitProjectPaused, Short: "project paused", Text: "project paused: resume it"}
	head := "Host far: 3 of 4 places free for 17 min while 5 tasks wait. "
	cases := []struct {
		name   string
		w      *model.Waiting
		behind int
		want   string
	}{
		{"root in the project", running, 4, head + "4 stand behind t-1, which is running."},
		{"root of the queue", started, 1, head + "1 stands behind t-1, which is queued."},
		{"root in another project", foreign, 2, head + "2 stand behind b-1 in b: it failed."},
		{"root without a clause", circle, 2, head + "2 stand behind t-1: waits in a circle: t-1 -> t-2."},
		{"no root", paused, 5, head + "5 of them wait: project paused."},
		{"ready", nil, 1, head + "1 of them waits: nothing holds them, yet none starts."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cause := IdleCause{Free: 3, Waiting: 5, Behind: c.behind, First: IdleTask{ID: "t-2", Wait: c.w}}
			if got := IdleSentence("far", cause, 4, 17*time.Minute+50*time.Second); got != c.want {
				t.Errorf("sentence\n got %q\nwant %q", got, c.want)
			}
		})
	}
	one := IdleSentence("far", IdleCause{Free: 1, Waiting: 1, Behind: 1}, 1, IdleAfter)
	if want := "Host far: 1 of 1 places free for 15 min while 1 task waits. 1 of them waits: " + readyWords + "."; one != want {
		t.Errorf("sentence\n got %q\nwant %q", one, want)
	}
}
