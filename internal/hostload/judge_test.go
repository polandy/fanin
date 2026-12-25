package hostload

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	testCores = 16
	testDisk  = "/srv/work"
	otherDisk = "/srv/trees"
)

var judgeStart = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// idle is a complete reading of an idle 16-core host with 100 GiB of memory.
func idle(change ...func(*Reading)) Reading {
	r := Reading{
		OS: "linux", Arch: "amd64", Cores: ptr(testCores), Load1: ptr(0.0),
		MemoryAvailable: ptr(uint64(100 * gib)), MemoryTotal: ptr(uint64(100 * gib)), SwapOut: ptr(uint64(1000)),
		Disks: []Disk{{Path: testDisk, Free: 100 * gib, Total: 200 * gib}},
	}
	for _, c := range change {
		c(&r)
	}
	return r
}

func perCore(v float64) func(*Reading) { return func(r *Reading) { r.Load1 = ptr(v * testCores) } }

func memory(available, total float64) func(*Reading) {
	return func(r *Reading) {
		r.MemoryAvailable, r.MemoryTotal = ptr(uint64(available*gib)), ptr(uint64(total*gib))
	}
}

func disk(free, total float64) func(*Reading) {
	return func(r *Reading) {
		r.Disks = []Disk{{Path: testDisk, Free: uint64(free * gib), Total: uint64(total * gib)}}
	}
}

func swapped(n uint64) func(*Reading) { return func(r *Reading) { r.SwapOut = ptr(n) } }

func mac(p Pressure) func(*Reading) {
	return func(r *Reading) { r.OS, r.MemoryPressure = "darwin", ptr(p) }
}

// host drives one judged host on a manual clock.
type host struct {
	Load
	clk *clock.Manual
}

func newHost() *host {
	return &host{Load: Load{Disks: []string{testDisk}, MaxWorkers: 100}, clk: clock.NewManual(judgeStart)}
}

// read moves the clock one probe on and observes r.
func (h *host) read(r Reading) Verdict {
	h.clk.Advance(ProbeInterval)
	h.State = h.Observe(r, h.clk.Now())
	return h.judge()
}

func (h *host) judge() Verdict { return h.Judge(h.clk.Now()) }

// fill reads r as often as a load needs to fill the host.
func (h *host) fill(r Reading) Verdict {
	for range LoadFullAfter - 1 {
		h.read(r)
	}
	return h.read(r)
}

// start asks for a start and books it when it is allowed.
func (h *host) start(c Class) Answer {
	a := h.Admit(c, h.clk.Now())
	if a.Start {
		h.Workers++
		h.Starts = append(h.Starts, Start{At: h.clk.Now(), Passed: a.Passes})
	}
	return a
}

// TestLD3OneChangeToFullAndOneToRoom: see SCENARIOS LD-3.
func TestLD3OneChangeToFullAndOneToRoom(t *testing.T) {
	h := newHost()
	last := h.read(idle(perCore(0.8))).State
	if last != model.HostLoadRoom {
		t.Fatalf("state = %s between the limits before anything was full, want room", last)
	}
	want := []struct {
		load   float64
		state  model.HostLoadState
		limit  float64
		lasted time.Duration
	}{
		{1.2, model.HostLoadRoom, LoadFullAt, 0}, {1.2, model.HostLoadRoom, LoadFullAt, 0},
		{1.2, model.HostLoadRoom, LoadFullAt, 0}, {1.2, model.HostLoadFull, LoadFullAt, 3 * ProbeInterval},
		{0.9, model.HostLoadFull, LoadRoomAt, 0},
		{0.6, model.HostLoadFull, LoadRoomAt, 0}, {0.9, model.HostLoadFull, LoadRoomAt, 0},
		{0.6, model.HostLoadFull, LoadRoomAt, 0}, {0.6, model.HostLoadRoom, LoadFullAt, 0},
	}
	changes := map[model.HostLoadState]int{}
	for i, w := range want {
		got := h.read(idle(perCore(w.load)))
		if d := cmp.Diff(Verdict{State: w.state, Measure: model.HostMeasureLoad, Value: *idle(perCore(w.load)).Load1 / testCores,
			Limit: w.limit, Unit: UnitPerCore, Kind: LimitSoft, For: w.lasted}, got); d != "" {
			t.Errorf("reading %d (-want +got):\n%s", i+1, d)
		}
		if got.State != last {
			changes[got.State]++
			last = got.State
		}
	}
	if d := cmp.Diff(map[model.HostLoadState]int{model.HostLoadFull: 1, model.HostLoadRoom: 1}, changes); d != "" {
		t.Errorf("changes (-want +got):\n%s", d)
	}
}

// TestLD3ReadingsOutOfRowDoNotCount: see SCENARIOS LD-3.
func TestLD3ReadingsOutOfRowDoNotCount(t *testing.T) {
	t.Run("the_same_reading_twice", func(t *testing.T) {
		h := newHost()
		h.fill(idle(perCore(1.2)))
		h.read(idle(perCore(0.6)))
		h.State = h.Observe(idle(perCore(0.6)), h.clk.Now())
		if got := h.judge().State; got != model.HostLoadFull {
			t.Errorf("state = %s after one reading given twice, want full", got)
		}
	})
	t.Run("a_gap_between_them", func(t *testing.T) {
		h := newHost()
		h.fill(idle(perCore(1.2)))
		h.read(idle(perCore(0.6)))
		h.clk.Advance(StaleAfter)
		if got := h.read(idle(perCore(0.6))).State; got != model.HostLoadFull {
			t.Errorf("state = %s on the first reading after a gap, want full", got)
		}
		if got := h.read(idle(perCore(0.6))).State; got != model.HostLoadRoom {
			t.Errorf("state = %s on the second reading after a gap, want room", got)
		}
	})
	t.Run("a_missing_field_between_them", func(t *testing.T) {
		h := newHost()
		h.fill(idle(perCore(1.2)))
		h.read(idle(perCore(0.6)))
		h.read(idle(func(r *Reading) { r.Load1 = nil }))
		if got := h.read(idle(perCore(0.6))).State; got != model.HostLoadFull {
			t.Errorf("state = %s, want full: the row was broken", got)
		}
	})
}

// TestLD3EachMeasureHasItsTwoLimits: see SCENARIOS LD-3.
func TestLD3EachMeasureHasItsTwoLimits(t *testing.T) {
	full := func(m model.HostMeasure, value, limit float64, unit Unit, kind LimitKind) Verdict {
		v := Verdict{State: model.HostLoadFull, Measure: m, Value: value, Limit: limit, Unit: unit, Kind: kind}
		if m == model.HostMeasureDisk {
			v.Path = testDisk
		}
		return v
	}
	cases := []struct {
		name                string
		over, between, room func(*Reading)
		want, held          Verdict
	}{
		{
			"memory_bytes", memory(3, 20), memory(5, 20), memory(7, 20),
			full(model.HostMeasureMemory, 3*gib, 4*gib, UnitBytes, LimitSoft),
			full(model.HostMeasureMemory, 5*gib, 6*gib, UnitBytes, LimitSoft),
		},
		{
			"memory_percent", memory(9, 100), memory(12, 100), memory(16, 100),
			full(model.HostMeasureMemory, 9, 10, UnitPercent, LimitSoft),
			full(model.HostMeasureMemory, 12, 15, UnitPercent, LimitSoft),
		},
		{
			"memory_hard", memory(4, 100), memory(7, 100), memory(16, 100),
			full(model.HostMeasureMemory, 4, 5, UnitPercent, LimitHard),
			full(model.HostMeasureMemory, 7, 10, UnitPercent, LimitSoft),
		},
		{
			"disk_bytes", disk(9, 100), disk(12, 100), disk(16, 100),
			full(model.HostMeasureDisk, 9*gib, 10*gib, UnitBytes, LimitHard),
			full(model.HostMeasureDisk, 12*gib, 15*gib, UnitBytes, LimitHard),
		},
		{
			"disk_percent", disk(40, 1000), disk(70, 1000), disk(90, 1000),
			full(model.HostMeasureDisk, 4, 5, UnitPercent, LimitHard),
			full(model.HostMeasureDisk, 7, 8, UnitPercent, LimitHard),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHost()
			if got := h.read(idle()).State; got != model.HostLoadRoom {
				t.Fatalf("state = %s on an idle reading, want room", got)
			}
			if d := cmp.Diff(c.want, h.read(idle(c.over))); d != "" {
				t.Errorf("over the limit (-want +got):\n%s", d)
			}
			if d := cmp.Diff(c.held, h.read(idle(c.between))); d != "" {
				t.Errorf("between the limits (-want +got):\n%s", d)
			}
			if got := h.read(idle(c.room)).State; got != model.HostLoadFull {
				t.Errorf("state = %s after one good reading, want full", got)
			}
			if got := h.read(idle(c.room)).State; got != model.HostLoadRoom {
				t.Errorf("state = %s after two good readings, want room", got)
			}
		})
	}
}

// TestLD3SwapNeedsTwoReadingsEachWay: see SCENARIOS LD-3.
func TestLD3SwapNeedsTwoReadingsEachWay(t *testing.T) {
	const fast = 40 << 20 // over 1 MiB/s in one 30 s probe
	h := newHost()
	steps := []struct {
		counter uint64
		state   model.HostLoadState
	}{
		{1, model.HostLoadRoom},              // no rate yet
		{1 + fast, model.HostLoadRoom},       // over, once
		{2 + fast, model.HostLoadRoom},       // under the limit: the row is broken
		{2 + 2*fast, model.HostLoadRoom},     // over, once
		{2 + 3*fast, model.HostLoadFull},     // over, twice
		{2 + 3*fast, model.HostLoadFull},     // none, once
		{3 + 3*fast, model.HostLoadFull},     // a little: the row is broken
		{3 + 3*fast, model.HostLoadFull},     // none, once
		{3 + 3*fast, model.HostLoadRoom},     // none, twice
		{3 + 3*fast + 1, model.HostLoadRoom}, // a little does not make it full
	}
	for i, s := range steps {
		got := h.read(idle(swapped(s.counter)))
		if got.State != s.state {
			t.Errorf("reading %d: %+v, want %s", i+1, got, s.state)
		}
		if i == 4 {
			want := Verdict{State: model.HostLoadFull, Measure: model.HostMeasureSwap, Value: float64(fast) / 30,
				Limit: 1 << 20, Unit: UnitRate, Kind: LimitSoft}
			if d := cmp.Diff(want, got); d != "" {
				t.Errorf("full by swap (-want +got):\n%s", d)
			}
		}
	}
}

// TestLD11MacOSPressureMakesTheHostFull: see SCENARIOS LD-11.
func TestLD11MacOSPressureMakesTheHostFull(t *testing.T) {
	h := newHost()
	want := Verdict{State: model.HostLoadFull, Measure: model.HostMeasureMemory, Value: PressureLevelWarn,
		Limit: PressureLevelWarn, Unit: UnitPressure, Kind: LimitSoft}
	if d := cmp.Diff(want, h.read(idle(mac(PressureWarn)))); d != "" {
		t.Errorf("warn (-want +got):\n%s", d)
	}
	want.Value, want.Limit, want.Kind = PressureLevelCritical, PressureLevelCritical, LimitHard
	if d := cmp.Diff(want, h.read(idle(mac(PressureCritical)))); d != "" {
		t.Errorf("critical (-want +got):\n%s", d)
	}
	h.read(idle(mac(PressureNormal)))
	if got := h.read(idle(mac(PressureNormal))).State; got != model.HostLoadRoom {
		t.Errorf("state = %s after two normal readings, want room", got)
	}
}

// TestLD4AnIdleHostTakesSevenStartsThenWaits: see SCENARIOS LD-4.
func TestLD4AnIdleHostTakesSevenStartsThenWaits(t *testing.T) {
	h := newHost()
	h.read(idle())
	starts := 0
	for range 10 {
		if h.start(ClassOrdinary).Start {
			starts++
		}
	}
	if starts != 7 {
		t.Errorf("%d starts in one pass, want 7", starts)
	}
	want := Answer{Verdict: Verdict{State: model.HostLoadFull, Measure: model.HostMeasureLoad, Value: 1, Limit: LoadFullAt,
		Unit: UnitPerCore, Kind: LimitSoft}}
	if d := cmp.Diff(want, h.start(ClassOrdinary)); d != "" {
		t.Errorf("the 8th (-want +got):\n%s", d)
	}
	if got := h.judge(); got.State != model.HostLoadRoom || got.Value != 0.875 {
		t.Errorf("host = %+v, want room at a charged load of 0.875", got)
	}
	h.clk.Advance(SettleTime - ProbeInterval - time.Second)
	h.read(idle())
	if a := h.start(ClassOrdinary); a.Start {
		t.Errorf("a start 1 s before the settling time is over: %+v", a)
	}
	h.clk.Advance(time.Second)
	for i := range 3 {
		if a := h.start(ClassOrdinary); !a.Start {
			t.Errorf("start %d after the settling time: %+v", i+1, a)
		}
	}
}

// TestLD4TheChargeCountsMemory: see SCENARIOS LD-4.
func TestLD4TheChargeCountsMemory(t *testing.T) {
	cases := []struct {
		name               string
		cores              int
		available, total   float64
		ordinary, priority int
		measure            model.HostMeasure
	}{
		{"8_GiB_available_takes_one", testCores, 8, 32, 1, 0, model.HostMeasureMemory},
		{"less_than_8_GiB_takes_only_a_priority_start", testCores, 7, 32, 0, 1, model.HostMeasureMemory},
		{"percent_of_a_large_host", testCores, 17, 100, 1, 1, model.HostMeasureMemory},
		{"an_idle_2_core_host_takes_only_a_priority_start", 2, 32, 32, 0, 1, model.HostMeasureLoad},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHost()
			h.read(idle(memory(c.available, c.total), func(r *Reading) { r.Cores = ptr(c.cores) }))
			n := 0
			a := h.start(ClassOrdinary)
			for ; a.Start; a = h.start(ClassOrdinary) {
				n++
			}
			if n != c.ordinary || a.Verdict.Measure != c.measure {
				t.Errorf("%d ordinary starts, then %+v; want %d, then %s", n, a.Verdict, c.ordinary, c.measure)
			}
			if a := h.start(ClassPriority); a.Start != (c.priority == 1) || a.Passes != a.Start {
				t.Errorf("priority = %+v, want %d starts", a, c.priority)
			}
		})
	}
}

// TestLD4AReadingIsJudgedWithTheChargeOfItsStarts: see SCENARIOS LD-4.
func TestLD4AReadingIsJudgedWithTheChargeOfItsStarts(t *testing.T) {
	h := newHost()
	h.read(idle())
	h.start(ClassOrdinary)
	h.start(ClassOrdinary)
	got := h.fill(idle(perCore(0.75)))
	if got.State != model.HostLoadFull || got.Value != 1 {
		t.Errorf("host = %+v, want full at 0.75 plus 4 of 16 cores", got)
	}
}

// TestLD6PriorityPassesASoftFullHostOncePerSettlingTime: see SCENARIOS LD-6.
func TestLD6PriorityPassesASoftFullHostOncePerSettlingTime(t *testing.T) {
	h := newHost()
	h.read(idle(perCore(1.2)))
	if a := h.start(ClassOrdinary); a.Start || a.Verdict.Measure != model.HostMeasureLoad {
		t.Errorf("ordinary = %+v, want held by the load", a)
	}
	if a := h.start(ClassPriority); !a.Start || !a.Passes || a.Verdict.State != model.HostLoadFull {
		t.Errorf("first priority start = %+v, want a pass", a)
	}
	for h.clk.Now().Before(h.Starts[0].At.Add(SettleTime - ProbeInterval)) {
		h.read(idle(perCore(1.2)))
		if a := h.start(ClassPriority); a.Start {
			t.Fatalf("second priority start at %s: %+v, want held", h.clk.Now(), a)
		}
	}
	h.read(idle(perCore(1.2)))
	if a := h.start(ClassOrdinary); a.Start {
		t.Errorf("ordinary = %+v after the settling time, want held", a)
	}
	if a := h.start(ClassPriority); !a.Passes {
		t.Errorf("priority = %+v after the settling time, want a pass", a)
	}
}

// TestLD6AStartOnAHostWithRoomUsesNoPass: see SCENARIOS LD-6.
func TestLD6AStartOnAHostWithRoomUsesNoPass(t *testing.T) {
	h := newHost()
	h.read(idle())
	if a := h.start(ClassPriority); !a.Start || a.Passes {
		t.Errorf("priority with room = %+v, want a start that is no pass", a)
	}
	h.read(idle(perCore(1.2)))
	if a := h.start(ClassPriority); !a.Passes {
		t.Errorf("priority = %+v, want the pass still there", a)
	}
}

// TestLD6NothingPassesAHardLimit: see SCENARIOS LD-6.
func TestLD6NothingPassesAHardLimit(t *testing.T) {
	noLoad := func(r *Reading) { r.Load1 = nil }
	cases := []struct {
		name     string
		reading  Reading
		workers  int
		measure  model.HostMeasure
		startNow bool
	}{
		{"max_workers", idle(), 100, model.HostMeasureWorkers, true},
		{"max_workers_on_a_soft_full_host", idle(perCore(1.2)), 100, model.HostMeasureWorkers, true},
		{"max_workers_on_an_unknown_host", idle(noLoad), 100, model.HostMeasureWorkers, true},
		{"disk", idle(disk(9, 100)), 0, model.HostMeasureDisk, false},
		{"disk_on_a_soft_full_host", idle(disk(9, 100), perCore(1.2)), 0, model.HostMeasureDisk, false},
		{"disk_on_an_unknown_host", idle(disk(9, 100), noLoad), 0, model.HostMeasureDisk, false},
		{"memory_below_5_percent", idle(memory(4, 100)), 0, model.HostMeasureMemory, false},
		{"memory_below_5_percent_with_the_charge", idle(memory(8, 100)), 0, model.HostMeasureMemory, false},
		{"critical_pressure", idle(mac(PressureCritical)), 0, model.HostMeasureMemory, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHost()
			h.Workers = c.workers
			h.read(c.reading)
			for _, class := range []Class{ClassOrdinary, ClassPriority} {
				a := h.Admit(class, h.clk.Now())
				if a.Start || a.Verdict.Kind != LimitHard || a.Verdict.Measure != c.measure {
					t.Errorf("%s = %+v, want held hard by %s", class, a, c.measure)
				}
			}
			if a := h.Admit(ClassStartNow, h.clk.Now()); a.Start != c.startNow {
				t.Errorf("start now = %+v, want start %v", a, c.startNow)
			}
		})
	}
}

// TestLD6StartNowSharesTheOnePass: see SCENARIOS LD-6.
func TestLD6StartNowSharesTheOnePass(t *testing.T) {
	h := newHost()
	h.read(idle(perCore(1.2)))
	h.start(ClassPriority)
	if a := h.start(ClassStartNow); a.Start {
		t.Errorf("start now = %+v right after a pass, want held", a)
	}
}

// TestLD6AnUnknownClassIsHeldLikeAnOrdinaryOne: see SCENARIOS LD-6.
func TestLD6AnUnknownClassIsHeldLikeAnOrdinaryOne(t *testing.T) {
	h := newHost()
	h.read(idle(perCore(1.2)))
	if a := h.start("urgent"); a.Start {
		t.Errorf("unknown class = %+v, want held", a)
	}
}

// TestLD5AHostWithoutAFullReadingIsUnknown: see SCENARIOS LD-5.
func TestLD5AHostWithoutAFullReadingIsUnknown(t *testing.T) {
	cases := []struct {
		name    string
		change  func(*Reading)
		measure model.HostMeasure
		reason  string
	}{
		{"no_cores", func(r *Reading) { r.Cores = nil }, model.HostMeasureLoad, "no cores"},
		{"zero_cores", func(r *Reading) { r.Cores = ptr(0) }, model.HostMeasureLoad, "cores 0"},
		{"no_load1", func(r *Reading) { r.Load1 = nil }, model.HostMeasureLoad, "no load1"},
		{"no_memory_available", func(r *Reading) { r.MemoryAvailable = nil }, model.HostMeasureMemory, "no memory_available"},
		{"no_memory_total", func(r *Reading) { r.MemoryTotal = nil }, model.HostMeasureMemory, "no memory_total"},
		{"zero_memory_total", func(r *Reading) { r.MemoryTotal = ptr(uint64(0)) }, model.HostMeasureMemory, "no memory_total"},
		{"macos_without_pressure", func(r *Reading) { r.OS = "darwin" }, model.HostMeasureMemory, "no memory_pressure"},
		{"a_pressure_nobody_knows", mac("odd"), model.HostMeasureMemory, `memory_pressure "odd"`},
		{"no_swap_out", func(r *Reading) { r.SwapOut = nil }, model.HostMeasureSwap, "no swap_out"},
		{"a_counter_that_went_backwards", swapped(999), model.HostMeasureSwap, "backwards, from 1000 to 999"},
		{"no_disk", func(r *Reading) { r.Disks = nil }, model.HostMeasureDisk, "no disk " + testDisk},
		{"a_disk_without_a_size", disk(0, 0), model.HostMeasureDisk, "no disk " + testDisk},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHost()
			h.read(idle())
			got := h.read(idle(c.change))
			reason := got.Reason
			got.Reason = ""
			if d := cmp.Diff(Verdict{State: model.HostLoadUnknown, Measure: c.measure, Kind: LimitSoft}, got); d != "" {
				t.Errorf("verdict (-want +got):\n%s", d)
			}
			if !strings.Contains(reason, c.reason) {
				t.Errorf("reason = %q, want it to name %q", reason, c.reason)
			}
			if a := h.start(ClassOrdinary); a.Start {
				t.Errorf("ordinary = %+v, want held", a)
			}
			if a := h.start(ClassPriority); !a.Passes {
				t.Errorf("priority = %+v, want a pass", a)
			}
			if a := h.start(ClassPriority); a.Start {
				t.Errorf("second priority = %+v, want held", a)
			}
			if got := h.read(idle()).State; got != model.HostLoadRoom {
				t.Errorf("state = %s on the next full reading, want room", got)
			}
		})
	}
}

// TestLD5AStaleOrMissingReadingIsUnknown: see SCENARIOS LD-5.
func TestLD5AStaleOrMissingReadingIsUnknown(t *testing.T) {
	h := newHost()
	want := Verdict{State: model.HostLoadUnknown, Measure: model.HostMeasureReading, Limit: 90, Unit: UnitSeconds,
		Kind: LimitSoft, Reason: "the host has given no reading yet"}
	if d := cmp.Diff(want, h.judge()); d != "" {
		t.Errorf("no reading (-want +got):\n%s", d)
	}
	h.read(idle(disk(9, 100)))
	h.clk.Advance(StaleAfter)
	if got := h.judge(); got.Measure != model.HostMeasureDisk {
		t.Errorf("verdict = %+v at exactly 90 s, want the reading still judged", got)
	}
	h.clk.Advance(time.Second)
	want.Value, want.Reason = 91, "the last reading is 1m31s old, limit 1m30s"
	if d := cmp.Diff(want, h.judge()); d != "" {
		t.Errorf("stale (-want +got):\n%s", d)
	}
	if a := h.start(ClassOrdinary); a.Start {
		t.Errorf("ordinary = %+v on a stale reading, want held", a)
	}
	h.Workers = h.MaxWorkers
	if a := h.start(ClassPriority); a.Start || a.Verdict.Measure != model.HostMeasureWorkers {
		t.Errorf("priority = %+v at max_workers, want held by the workers", a)
	}
	h.Workers = 0
	if a := h.start(ClassPriority); !a.Passes {
		t.Errorf("priority = %+v on a stale reading, want a pass", a)
	}
}

// TestLD5AnUnreadMeasureKeepsItsHysteresis: see SCENARIOS LD-5.
func TestLD5AnUnreadMeasureKeepsItsHysteresis(t *testing.T) {
	h := newHost()
	h.read(idle(disk(9, 100)))
	h.read(idle(func(r *Reading) { r.Disks = nil }))
	if a := h.Admit(ClassPriority, h.clk.Now()); !a.Passes {
		t.Errorf("priority = %+v, want a pass: this reading does not judge the disk", a)
	}
	if got := h.read(idle(disk(12, 100))); got.State != model.HostLoadFull {
		t.Errorf("verdict = %+v, want still full between the limits", got)
	}
}

// TestLD5TheTightestDiskDecides: see SCENARIOS LD-5.
func TestLD5TheTightestDiskDecides(t *testing.T) {
	h := newHost()
	h.Disks = []string{testDisk, otherDisk}
	r := idle()
	r.Disks = append(r.Disks, Disk{Path: otherDisk, Free: 9 * gib, Total: 100 * gib})
	if got := h.read(r); got.State != model.HostLoadFull || got.Path != otherDisk {
		t.Errorf("verdict = %+v, want full by %s", got, otherDisk)
	}
	h = newHost()
	h.Disks = nil
	if got := h.read(idle(func(r *Reading) { r.Disks = nil })).State; got != model.HostLoadRoom {
		t.Errorf("state = %s without a path to judge, want room", got)
	}
}

// TestLD6AMissingInputHidesNoHardLimit: see SCENARIOS LD-6.
func TestLD6AMissingInputHidesNoHardLimit(t *testing.T) {
	macNoPressure := func(r *Reading) { r.OS = osDarwin }
	noAvailable := func(r *Reading) { r.MemoryAvailable = nil }
	noTotal := func(r *Reading) { r.MemoryTotal = nil }
	cases := []struct {
		name     string
		readings []Reading
		measure  model.HostMeasure
		held     bool
	}{
		{"a_full_disk_beside_a_missing_one", []Reading{idle(disk(9, 100))}, model.HostMeasureDisk, true},
		{"a_disk_still_full_between_its_limits", []Reading{idle(disk(9, 100)), idle(disk(12, 100))}, model.HostMeasureDisk, true},
		{"a_disk_with_space_beside_a_missing_one", []Reading{idle()}, model.HostMeasureDisk, false},
		{"memory_without_pressure", []Reading{idle(macNoPressure, memory(4, 100))}, model.HostMeasureMemory, true},
		{"memory_without_pressure_with_the_charge", []Reading{idle(macNoPressure, memory(8, 100))}, model.HostMeasureMemory, true},
		{"memory_with_an_odd_pressure", []Reading{idle(mac("odd"), memory(4, 100))}, model.HostMeasureMemory, true},
		{"soft_memory_without_pressure", []Reading{idle(macNoPressure, memory(12, 100))}, model.HostMeasureMemory, false},
		{"critical_pressure_without_available", []Reading{idle(mac(PressureCritical), noAvailable)}, model.HostMeasureMemory, true},
		{"critical_pressure_without_total", []Reading{idle(mac(PressureCritical), noTotal)}, model.HostMeasureMemory, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHost()
			if c.measure == model.HostMeasureDisk {
				h.Disks = []string{otherDisk, testDisk}
			}
			for _, r := range c.readings {
				h.read(r)
			}
			for _, class := range []Class{ClassPriority, ClassStartNow} {
				a := h.Admit(class, h.clk.Now())
				if a.Start == c.held || a.Verdict.Measure != c.measure || (a.Verdict.Kind == LimitHard) != c.held {
					t.Errorf("%s = %+v, want held hard by %s: %v", class, a, c.measure, c.held)
				}
			}
			if a := h.Admit(ClassOrdinary, h.clk.Now()); a.Start {
				t.Errorf("ordinary = %+v, want held", a)
			}
		})
	}
}

// TestLD6TheVerdictNamesTheMeasuresInOrder: see SCENARIOS LD-6.
func TestLD6TheVerdictNamesTheMeasuresInOrder(t *testing.T) {
	h := newHost()
	for i := range uint64(3) {
		h.read(idle(memory(13, 100), swapped(i*(40<<20))))
	}
	if got := h.judge(); got.Measure != model.HostMeasureSwap {
		t.Fatalf("host = %+v, want full by swap", got)
	}
	if a := h.Admit(ClassOrdinary, h.clk.Now()); a.Verdict.Measure != model.HostMeasureMemory {
		t.Errorf("ordinary = %+v, want memory named before swap", a)
	}
}
