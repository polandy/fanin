package sched

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

const (
	holdCores = 16
	holdGiB   = uint64(1) << 30
	// holdDisk is the one disk path a judgeWatch judges.
	holdDisk = "/srv/work"
	// holdTopProject is the project of rank top.
	holdTopProject = "top"
	// holdNeed is a label no host of the hold tests has.
	holdNeed = "gpu"
)

// judgeWatch is a LoadWatch with placement.load enforce on the real judge: one host, its readings given by the test.
type judgeWatch struct {
	mu   sync.Mutex
	load hostload.Load
	now  func() time.Time
	// passes is whether the last admitted answer used the pass; started are the booked runs in order.
	passes  bool
	started []model.RunID
	// err fails every Watch while it is set.
	err error
}

func newJudgeWatch(h *harness) *judgeWatch {
	return &judgeWatch{now: h.clk.Now, load: hostload.Load{MaxWorkers: 100, Disks: []string{holdDisk}}}
}

// read takes a reading of load per core, with 64 of 128 GiB available and diskFree GiB free of 1000, at now.
func (j *judgeWatch) read(perCore float64, diskFree uint64) {
	j.readWith(perCore, diskFree, func(*hostload.Reading) {})
}

// fill reads perCore as often as a load needs to fill the host, a probe apart on h's clock.
func (j *judgeWatch) fill(h *harness, perCore float64) {
	for i := range hostload.LoadFullAfter {
		if i > 0 {
			h.clk.Advance(hostload.ProbeInterval)
		}
		j.read(perCore, 500)
	}
}

func (j *judgeWatch) readWith(perCore float64, diskFree uint64, edit func(*hostload.Reading)) {
	cores, load1, avail, total, swap := holdCores, perCore*holdCores, 64*holdGiB, 128*holdGiB, uint64(0)
	r := hostload.Reading{OS: "linux", Arch: "amd64", Cores: &cores, Load1: &load1, MemoryAvailable: &avail,
		MemoryTotal: &total, SwapOut: &swap, Disks: []hostload.Disk{{Path: holdDisk, Free: diskFree * holdGiB, Total: 1000 * holdGiB}}}
	edit(&r)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.load.State = j.load.Observe(r, j.now())
}

func (j *judgeWatch) Holds() bool { return true }

func (j *judgeWatch) Watch(_ context.Context, _ model.Task, _ config.Project, class hostload.Class, at Placement,
	picking []hostload.Class) (Placement, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.err != nil {
		return Placement{}, j.err
	}
	now, l := j.now(), j.load
	l.Starts = slices.Clone(l.Starts)
	for _, c := range picking {
		l.Starts = append(l.Starts, hostload.Start{At: now, Passed: l.Admit(c, now).Passes})
		l.Workers++
	}
	a := l.Admit(class, now)
	if a.Start {
		j.passes = a.Passes
		return at, nil
	}
	at.Candidates = []Candidate{{Host: at.Host, Reason: LoadReason(at.Host, a.Verdict)}}
	at.Host = ""
	return at, nil
}

func (j *judgeWatch) Choose(context.Context, []string, map[string][]hostload.Class, hostload.Class) (LoadChoice, error) {
	return LoadChoice{}, nil
}

func (j *judgeWatch) Started(_ string, run model.RunID, at time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.load.Starts = append(j.load.Starts, hostload.Start{At: at, Passed: j.passes})
	j.load.Workers++
	j.started = append(j.started, run)
}

func (j *judgeWatch) booked() []model.RunID {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.started)
}

func (j *judgeWatch) set(fn func(l *hostload.Load)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	fn(&j.load)
}

// holdHarness is a harness whose scheduler holds on j; extra fanin projects on local are added by name and rank.
func holdHarness(t *testing.T, ranks map[string]model.ProjectRank) (*harness, *judgeWatch) {
	t.Helper()
	cfg := testConfig()
	cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 10, 11
	for _, name := range slices.Sorted(maps.Keys(ranks)) {
		p := cfg.Projects[0]
		p.Name, p.Path, p.Rank = name, "/r/"+name, ranks[name]
		cfg.Projects = append(cfg.Projects, p)
	}
	h := newHarness(t, cfg)
	j := newJudgeWatch(h)
	h.loads = j
	return h, j
}

// see SCENARIOS LD-2: a full host holds an ordinary start without a picker or a run, with wait kind host_full; two
// readings under the room limit let it start.
func TestLD2EnforceHoldsAStartWhileTheHostIsFull(t *testing.T) {
	h, j := holdHarness(t, nil)
	j.fill(h, 1.2)
	h.addTask(model.Task{ID: "a1", Title: titlePicked})
	h.start()
	h.until(func() bool { return len(h.waitsOf("a1", model.WaitHostFull)) == 1 })
	h.quiet()
	if runs, picks := len(h.runs("a1")), h.pk.calls(); runs != 0 || picks != 0 {
		t.Errorf("a1 has %d runs and %d picks, want none while the host is full", runs, picks)
	}
	want := []string{"host local is full (load 1.2 per core for 1.5 min, limit 1.0)"}
	if diff := gocmp.Diff(want, h.waitsOf("a1", model.WaitHostFull)); diff != "" {
		t.Errorf("waits (-want +got):\n%s", diff)
	}
	if got := h.task("a1"); got.State != model.TaskQueued {
		t.Errorf("a1 is %s, want queued: a load wait changes no state", got.State)
	}
	h.noBackground()
	h.onLoop(func(ctx context.Context) {
		h.clk.Advance(2 * stallLimit)
		j.read(1.2, 500)
		if err := h.s.watchStalls(ctx); err != nil {
			t.Errorf("watchStalls = %v", err)
		}
	})
	if qs := h.stallQuestions(); len(qs) != 0 {
		t.Errorf("questions = %+v, want no stalled loop for a task that waits for the load (WD-13)", qs)
	}
	h.clk.Advance(hostload.ProbeInterval)
	j.read(0.6, 500)
	h.quiet()
	if len(h.runs("a1")) != 0 {
		t.Fatal("a1 started after one reading under the room limit, want two in a row")
	}
	h.clk.Advance(hostload.ProbeInterval)
	j.read(0.6, 500)
	h.quiet()
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
}

// see SCENARIOS LD-2: the wait names the host, the measure, its value and its limit, and what lets the task start.
func TestLD2TheWaitSaysWhy(t *testing.T) {
	full := func(words string, ahead int) Candidate {
		return Candidate{Host: "A", Reason: PlaceReason{Kind: PlaceFull, Text: "host A is full (" + words + ")", Ahead: ahead}}
	}
	stale := LoadReason("A", hostload.Verdict{State: model.HostLoadUnknown, Measure: model.HostMeasureReading,
		Value: 120, Reason: "the last reading is 2m0s old, limit 1m30s"})
	for _, c := range []struct {
		name, want string
		of         Candidate
	}{
		{"LD-2_load", "waits: host A is full (load 3.1 per core, limit 1.0). It starts when host A has room",
			full("load 3.1 per core, limit 1.0", 0)},
		{"LD-2_memory", "waits: host A is full (2 GiB memory left, limit 4 GiB). It starts when host A has room",
			full("2 GiB memory left, limit 4 GiB", 0)},
		{"LD-18_tasks_ahead", "waits: host A is full (6 of 6 workers). 2 tasks of top-ranked projects start before it",
			full("6 of 6 workers", 2)},
		{"LD-18_one_task_ahead", "waits: host A is full (6 of 6 workers). 1 task of a top-ranked project starts before it",
			full("6 of 6 workers", 1)},
		{"LD-5_no_reading_for_two_minutes", "waits: host A has given no load reading for 2 min",
			Candidate{Host: "A", Reason: stale}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := hostWaitText(Placement{Candidates: []Candidate{c.of}}, ""); got != c.want {
				t.Errorf("text = %q, want %q", got, c.want)
			}
		})
	}
	if got := LoadReason("A", hostload.Verdict{State: model.HostLoadUnknown, Measure: model.HostMeasureReading,
		Value: 45}).Text; got != "host A has given no load reading for 45 s" {
		t.Errorf("a young age reads %q", got)
	}
}

// see SCENARIOS LD-4: ten ready tasks of three projects on an idle 16-core host: seven start, by fix lane, rank and
// longest waiting whatever the order of the project files, and three wait until the charge has settled.
func TestLD4AnIdleHostServesTheWaitersInOrder(t *testing.T) {
	h, j := holdHarness(t, map[string]model.ProjectRank{"q": model.RankNormal, "r": model.RankNormal, holdTopProject: model.RankTop})
	add := func(task model.Task, project string) {
		h.addTask(inProject(task, project))
		h.clk.Advance(time.Second)
	}
	for _, id := range []model.TaskID{"q1", "q2", "q3"} {
		add(ownerTask(id), "q")
	}
	add(ownerTask("r1"), "r")
	add(ownerTask("r2"), "r")
	for _, id := range []model.TaskID{"p1", "p2", "p3", "p4"} {
		add(ownerTask(id), holdTopProject)
	}
	fix := ownerTask("rf")
	fix.FixLane = true
	add(fix, "r")
	j.read(0, 500)
	h.start()
	h.until(func() bool { return len(j.booked()) == 7 })
	h.quiet()
	var got []model.TaskID
	for _, run := range j.booked() {
		got = append(got, model.TaskID(strings.TrimSuffix(string(run), "-run-1")))
	}
	if diff := gocmp.Diff([]model.TaskID{"rf", "p1", "p2", "p3", "p4", "q1", "q2"}, got); diff != "" {
		t.Errorf("start order (-want +got):\n%s", diff)
	}
	for _, id := range []model.TaskID{"q3", "r1", "r2"} {
		h.until(func() bool { return len(h.waitsOf(id, model.WaitHostFull)) > 0 })
		if len(h.runs(id)) != 0 {
			t.Errorf("%s has a run, want it to wait for the charge to settle", id)
		}
	}
	h.clk.Advance(hostload.SettleTime)
	j.read(0, 500)
	h.quiet()
	h.until(func() bool { return len(j.booked()) == 10 })
}

// see SCENARIOS LD-4: a start that waits for its picker is charged, so the host's last room goes to one pick only.
func TestLD4AStartInItsPickIsCharged(t *testing.T) {
	h, j := holdHarness(t, nil)
	j.read(0.75, 500) // (12 + 2) / 16 starts one, (12 + 4) / 16 is 1.0
	h.addTask(model.Task{ID: "a1", Title: titlePicked})
	h.addTask(model.Task{ID: "a2", Title: titlePicked})
	h.start()
	h.until(func() bool { return len(j.booked()) == 1 })
	h.quiet()
	if n := h.pk.calls(); n != 1 {
		t.Errorf("picks = %d, want 1: the second start is charged with the first one's pick", n)
	}
	if n := len(h.runs("a1")) + len(h.runs("a2")); n != 1 {
		t.Errorf("%d runs, want one: the host had room for one start", n)
	}
}

// see SCENARIOS LD-5: a reading without memory_available, or one older than 90 s, holds an ordinary start; the wait
// names the reading.
func TestLD5AnUnknownHostHoldsAnOrdinaryStart(t *testing.T) {
	t.Run("LD-5_a_reading_without_memory_available", func(t *testing.T) {
		h, j := holdHarness(t, nil)
		j.readWith(0.1, 500, func(r *hostload.Reading) { r.MemoryAvailable = nil })
		h.addTask(ownerTask("a1"))
		h.start()
		h.until(func() bool { return len(h.waitsOf("a1", model.WaitHostFull)) > 0 })
		if got := h.waitsOf("a1", model.WaitHostFull)[0]; !strings.Contains(got, "memory_available") {
			t.Errorf("wait = %q, want it to name the missing memory_available", got)
		}
		if len(h.runs("a1")) != 0 {
			t.Error("a1 started on an unknown host")
		}
	})
	t.Run("LD-5_a_stale_reading", func(t *testing.T) {
		h, j := holdHarness(t, nil)
		j.read(0.1, 500)
		h.clk.Advance(2 * time.Minute)
		h.addTask(ownerTask("a1"))
		h.start()
		h.until(func() bool { return len(h.waitsOf("a1", model.WaitHostFull)) > 0 })
		if got := h.waitsOf("a1", model.WaitHostFull)[0]; got != "host local has given no load reading for 2 min" {
			t.Errorf("wait = %q, want the age of the reading", got)
		}
		if len(h.runs("a1")) != 0 {
			t.Error("a1 started on a host with a stale reading")
		}
	})
}

// see SCENARIOS LD-6: on a soft-full host the fix lane passes at once, a high task once the settling time has passed,
// an ordinary task never; at a hard limit none of them starts.
func TestLD6PassesOfAFullHost(t *testing.T) {
	ranks := map[string]model.ProjectRank{"fix": model.RankNormal, "high": model.RankNormal}
	tasks := func(h *harness) {
		fix := ownerTask("f1")
		fix.FixLane = true
		h.addTask(inProject(fix, "fix"))
		high := ownerTask("h1")
		high.Priority = model.PriorityHigh
		h.addTask(inProject(high, "high"))
		h.addTask(ownerTask("o1"))
	}
	t.Run("LD-6_soft_full", func(t *testing.T) {
		h, j := holdHarness(t, ranks)
		j.read(1.2, 500)
		tasks(h)
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(func() bool { return len(h.waitsOf("h1", model.WaitHostFull)) > 0 })
		if len(h.runs("h1"))+len(h.runs("o1")) != 0 {
			t.Fatal("a second start passed the soft-full host within the settling time")
		}
		h.clk.Advance(hostload.SettleTime)
		j.read(1.2, 500)
		h.quiet()
		h.until(h.runIn(RunID("h1", 1), model.RunWorking))
		h.quiet()
		if len(h.runs("o1")) != 0 {
			t.Error("the ordinary task passed a soft-full host")
		}
	})
	for name, hard := range map[string]func(j *judgeWatch){
		"max_workers": func(j *judgeWatch) {
			j.read(1.2, 500)
			j.set(func(l *hostload.Load) { l.MaxWorkers = 0 })
		},
		"disk": func(j *judgeWatch) { j.read(1.2, 5) },
	} {
		t.Run("LD-6_hard_"+name, func(t *testing.T) {
			h, j := holdHarness(t, ranks)
			hard(j)
			tasks(h)
			h.start()
			h.until(func() bool { return len(h.waitsOf("o1", model.WaitHostFull)) > 0 })
			h.until(func() bool { return len(h.waitsOf("f1", model.WaitHostFull)) > 0 })
			h.quiet()
			if n := len(j.booked()); n != 0 {
				t.Errorf("%d starts passed a hard limit, want none", n)
			}
		})
	}
}

// see SCENARIOS LD-7: a handover's fresh run is not held on a host that is full.
func TestLD7AHandoverIsNotHeld(t *testing.T) {
	h, j := holdHarness(t, nil)
	j.read(0, 500)
	h.start()
	run := h.startOwner("a1")
	j.set(func(l *hostload.Load) { l.MaxWorkers = 1 })
	j.read(1.5, 500)
	h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
	h.until(h.runIn(RunID("a1", 2), model.RunWorking))
	if diff := gocmp.Diff([]model.RunID{RunID("a1", 1), RunID("a1", 2)}, j.booked()); diff != "" {
		t.Errorf("booked starts (-want +got):\n%s", diff)
	}
}

// see SCENARIOS LD-19: a normal project takes the slot that no top-ranked task can use.
func TestLD19ANormalProjectTakesTheSlotNoTopTaskCanUse(t *testing.T) {
	h, j := holdHarness(t, map[string]model.ProjectRank{holdTopProject: model.RankTop})
	h.cfg.Projects[2].MaxParallel = 1
	j.read(0, 500)
	h.addTask(inProject(ownerTask("p1"), holdTopProject))
	h.addTask(inProject(ownerTask("p2"), holdTopProject))
	h.addTask(ownerTask("a1"))
	h.start()
	h.until(func() bool { return len(j.booked()) == 2 })
	h.quiet()
	if diff := gocmp.Diff([]model.RunID{RunID("p1", 1), RunID("a1", 1)}, j.booked()); diff != "" {
		t.Errorf("starts (-want +got):\n%s", diff)
	}
	if got := h.waitsOf("p2", model.WaitSlotsBusy); len(got) == 0 || len(h.waitsOf("p2", model.WaitHostFull)) != 0 {
		t.Errorf("p2 waits %q, want slots_busy and not the host", got)
	}
}

// see SCENARIOS LD-2: a watch that fails names no host, so the step fails closed: no start, the error is logged, and
// the next pass tries again.
func TestLD2AFailingWatchStartsNothing(t *testing.T) {
	h, j := holdHarness(t, nil)
	j.read(0, 500)
	j.err = errUnitPlace
	h.addTask(ownerTask("a1"))
	h.start()
	h.until(h.logged(errUnitPlace.Error()))
	if len(h.runs("a1")) != 0 {
		t.Fatal("a1 started beside a failed watch")
	}
	j.mu.Lock()
	j.err = nil
	j.mu.Unlock()
	h.clk.Advance(time.Minute)
	j.read(0, 500)
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
}

// see SCENARIOS LD-2: a wait the store refuses to record fails the step and starts nothing; it is recorded once the
// store takes it.
func TestLD2AnUnrecordableWaitStartsNothing(t *testing.T) {
	h, j := holdHarness(t, nil)
	j.read(1.2, 500)
	h.start()
	h.fault("queue_wait", "INSERT")
	h.addTask(ownerTask("a1"))
	h.until(h.logged("record the wait kind host_full of a1"))
	if len(h.runs("a1")) != 0 {
		t.Fatal("a1 started beside an unrecorded wait")
	}
	h.clearFault("queue_wait", "INSERT")
	h.clk.Advance(time.Minute)
	j.read(1.2, 500)
	h.until(func() bool { return len(h.waitsOf("a1", model.WaitHostFull)) == 1 })
	if len(h.runs("a1")) != 0 {
		t.Error("a1 started on a full host")
	}
}

// see SCENARIOS LD-18: a project offers only a task its fill can start now, so a fix task behind a busy lane does not
// lend the fix-lane turn to an ordinary task ahead of a top-ranked one.
func TestLD18AnOfferIsATaskTheFillCanStart(t *testing.T) {
	h, j := holdHarness(t, map[string]model.ProjectRank{holdTopProject: model.RankTop})
	h.cfg.Projects[0].FixLaneSlots = 1
	j.set(func(l *hostload.Load) { l.MaxWorkers = 1 })
	j.read(0, 500)
	h.laneTask("f1")
	h.start()
	h.until(func() bool { return len(j.booked()) == 1 })
	h.laneTask("f2")
	h.addTask(ownerTask("a1"))
	h.addTask(inProject(ownerTask("p1"), holdTopProject))
	h.until(func() bool { return len(h.waitsOf("p1", model.WaitHostFull)) > 0 })
	h.onLoop(func(context.Context) { // between two passes, so one pass never judges a1 and p1 by different limits
		j.set(func(l *hostload.Load) { l.MaxWorkers = 2 })
		h.clk.Advance(time.Minute)
		j.read(0, 500)
	})
	h.until(func() bool { return len(j.booked()) == 2 })
	h.quiet()
	if diff := gocmp.Diff([]model.RunID{RunID("f1", 1), RunID("p1", 1)}, j.booked()); diff != "" {
		t.Errorf("starts (-want +got):\n%s", diff)
	}
}

func TestLD18AFixTaskWithoutAHostIsNoOffer(t *testing.T) {
	h, j := holdHarness(t, map[string]model.ProjectRank{holdTopProject: model.RankTop})
	h.cfg.Projects[0].FixLaneSlots = 1
	h.cfg.Projects[0].NeedsRules = []config.NeedsRule{{Label: holdNeed, Needs: []string{holdNeed}}}
	j.set(func(l *hostload.Load) { l.MaxWorkers = 1 })
	j.read(0, 500)
	fix := ownerTask("f1")
	fix.FixLane, fix.Labels = true, []string{holdNeed}
	h.addTask(fix)
	h.addTask(ownerTask("a1"))
	h.addTask(inProject(ownerTask("p1"), holdTopProject))
	h.start()
	h.until(func() bool { return len(j.booked()) == 1 })
	h.quiet()
	if diff := gocmp.Diff([]model.RunID{RunID("p1", 1)}, j.booked()); diff != "" {
		t.Errorf("starts (-want +got):\n%s", diff)
	}
}
