package main

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
)

// see SCENARIOS UI-38: a full host gives its state, sentence, numbers with limits and the tasks it would hold.
func TestUI38SnapshotOfAFullHost(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.reads(49.6, 49.6, 49.6, 49.6)
	r.start("t1", hostload.ClassOrdinary)
	held := r.clk.Now()
	r.clk.Advance(time.Second)
	r.start("t2", hostload.ClassOrdinary)
	got, ok := r.k.Snapshot(loadHost)
	if !ok {
		t.Fatal("Snapshot ok = false, want a block in observe mode")
	}
	if got.State != string(model.HostLoadFull) || got.Mode != string(config.PlacementObserve) || got.Measure != string(model.HostMeasureLoad) || got.Sentence != "Full: load 3.1 per core for 1.5 min, limit 1.0" {
		t.Errorf("verdict = %q %q %q %q", got.State, got.Mode, got.Measure, got.Sentence)
	}
	if d := cmp.Diff([]string{"t1", "t2"}, got.HeldTasks); d != "" {
		t.Errorf("HeldTasks (-want +got):\n%s", d)
	}
	if got.HeldSince == nil || !got.HeldSince.Equal(held) {
		t.Errorf("HeldSince = %v, want %v", got.HeldSince, held)
	}
	if got.LoadPerCore == nil || got.MemoryAvailableBytes == nil || got.DiskFreeBytes == nil || got.Workers.Limit == 0 {
		t.Errorf("numbers = %+v, want load, memory, disk and workers with limits", got)
	}
	if got.ReadingAgeSeconds == nil || got.Settling != 2 {
		t.Errorf("age %v, settling %d; want an age and 2 settling starts", got.ReadingAgeSeconds, got.Settling)
	}
}

// see SCENARIOS UI-38: a held task that is admitted or not asked again for a settling time is no longer held.
func TestUI38HeldTasksLeave(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.fill()
	if _, err := r.place("t1", hostload.ClassOrdinary); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(hostload.SettleTime + time.Second)
	r.reads(idle, idle)
	got, _ := r.k.Snapshot(loadHost)
	if len(got.HeldTasks) != 0 || got.HeldSince != nil {
		t.Errorf("held = %v since %v, want none after a settling time", got.HeldTasks, got.HeldSince)
	}
	r.fill()
	if _, err := r.place("t2", hostload.ClassOrdinary); err != nil {
		t.Fatal(err)
	}
	r.reads(idle, idle, idle)
	if _, err := r.place("t2", hostload.ClassOrdinary); err != nil {
		t.Fatal(err)
	}
	if got, _ = r.k.Snapshot(loadHost); len(got.HeldTasks) != 0 {
		t.Errorf("held = %v, want none once the host admits t2", got.HeldTasks)
	}
}

// see SCENARIOS UI-39: a host without a reading is unknown with its reason, never room; one the keeper never saw too.
func TestUI39SnapshotWithoutAReading(t *testing.T) {
	r := newLoadRig(t, config.PlacementEnforce)
	for _, host := range []string{loadHost, "unlisted"} {
		got, ok := r.k.Snapshot(host)
		if !ok || got.State != string(model.HostLoadUnknown) || got.Mode != string(config.PlacementEnforce) || got.Measure != string(model.HostMeasureReading) {
			t.Errorf("%s: Snapshot = %+v %v, want unknown by its reading", host, got, ok)
		}
		if got.Sentence != "No reading: the host has given no reading yet" || got.ReadingAgeSeconds != nil || got.LoadPerCore != nil {
			t.Errorf("%s: sentence %q, age %v, load %v; want the reason and no numbers", host, got.Sentence, got.ReadingAgeSeconds, got.LoadPerCore)
		}
		if got.HeldTasks == nil {
			t.Errorf("%s: HeldTasks is nil, want an empty list", host)
		}
	}
}

// see SCENARIOS UI-40: with placement.load off there is no block.
func TestUI40SnapshotOffHasNoBlock(t *testing.T) {
	r := newLoadRig(t, config.PlacementOff)
	r.fill()
	if got, ok := r.k.Snapshot(loadHost); ok {
		t.Errorf("Snapshot = %+v, want none while off", got)
	}
}

// see SCENARIOS UI-38: each measure names its value and limit in its own unit.
func TestUI38SentenceByMeasure(t *testing.T) {
	cases := map[string]struct {
		v    hostload.Verdict
		want string
	}{
		"workers":        {hostload.Verdict{State: model.HostLoadFull, Measure: model.HostMeasureWorkers, Unit: hostload.UnitWorkers, Value: 6, Limit: 6}, "Full: workers 6, limit 6"},
		"memory_bytes":   {hostload.Verdict{State: model.HostLoadFull, Measure: model.HostMeasureMemory, Unit: hostload.UnitBytes, Value: 2 << 30, Limit: 4 << 30}, "Full: memory 2.0 GiB, limit 4.0 GiB"},
		"memory_percent": {hostload.Verdict{State: model.HostLoadFull, Measure: model.HostMeasureMemory, Unit: hostload.UnitPercent, Value: 8, Limit: 10}, "Full: memory 8 %, limit 10 %"},
		"disk":           {hostload.Verdict{State: model.HostLoadFull, Measure: model.HostMeasureDisk, Unit: hostload.UnitBytes, Value: 8 << 30, Limit: 10 << 30, Path: "/srv/work"}, "Full: disk 8.0 GiB free on /srv/work, limit 10.0 GiB"},
		"swap":           {hostload.Verdict{State: model.HostLoadFull, Measure: model.HostMeasureSwap, Unit: hostload.UnitRate, Value: 2 << 20, Limit: 1 << 20}, "Full: swap 2.0 MiB/s, limit 1.0 MiB/s"},
		"room":           {hostload.Verdict{State: model.HostLoadRoom}, "Has room"},
		"unknown":        {hostload.Verdict{State: model.HostLoadUnknown, Reason: "the last reading is 2m0s old, limit 1m30s"}, "No reading: the last reading is 2m0s old, limit 1m30s"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := sentenceOf(c.v); got != c.want {
				t.Errorf("sentenceOf = %q, want %q", got, c.want)
			}
		})
	}
}

// see SCENARIOS UI-38: the snapshot names the mode in force, so enforce lists the tasks it holds.
func TestUI38TheSnapshotNamesTheMode(t *testing.T) {
	r := newLoadRig(t, config.PlacementEnforce)
	r.fill()
	r.start("t1", hostload.ClassOrdinary)
	got, ok := r.k.Snapshot(loadHost)
	if !ok || got.Mode != string(config.PlacementEnforce) || len(got.HeldTasks) != 1 {
		t.Errorf("Snapshot = %+v, %v; want the mode enforce holding t1", got, ok)
	}
}

// see SCENARIOS UI-38: a host with room lists no held task, and a task asked for another host leaves the first one's list.
func TestUI38RoomHostHoldsNothingAndAMovedTaskLeaves(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.fill()
	if _, err := r.place("t1", hostload.ClassOrdinary); err != nil {
		t.Fatal(err)
	}
	p, _ := r.live.Current().Project(loadLocal)
	if _, err := r.k.Watch(t.Context(), model.Task{ID: "t1", Project: loadLocal}, p, hostload.ClassOrdinary,
		sched.Placement{Host: config.HostLocal, Candidates: []sched.Candidate{{Host: config.HostLocal}}}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.k.Snapshot(loadHost); len(got.HeldTasks) != 0 {
		t.Errorf("held = %v, want none after t1 was asked for another host", got.HeldTasks)
	}
	if _, err := r.place("t2", hostload.ClassOrdinary); err != nil {
		t.Fatal(err)
	}
	r.reads(idle, idle, idle)
	got, _ := r.k.Snapshot(loadHost)
	if got.State != string(model.HostLoadRoom) || len(got.HeldTasks) != 0 || got.HeldSince != nil {
		t.Errorf("state %s, held %v since %v; want room without held tasks", got.State, got.HeldTasks, got.HeldSince)
	}
}
