package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	loadHost    = "host-a"
	loadRemote  = "far"
	loadLocal   = "near"
	loadWorkdir = "/srv/work-a"
	loadAddress = "a.example.org"
	loadCores   = 16
	busy        = 20.0
	idle        = 1.0
	gib         = uint64(1) << 30
	noLoadText  = "no load reading"
)

var errWrite = errors.New("disk full")

// loadReader is the reader of this host: it answers load1 and records the asked disks.
type loadReader struct {
	load1 float64
	asked [][]string
}

func (r *loadReader) Read(_ context.Context, disks []string) hostload.Reading {
	r.asked = append(r.asked, disks)
	return *reading(r.load1, disks...)
}

func reading(load1 float64, disks ...string) *hostload.Reading {
	cores, available, total, swap := loadCores, 64*gib, 128*gib, uint64(0)
	pressure := hostload.PressureNormal
	r := &hostload.Reading{OS: "darwin", Arch: "arm64", Cores: &cores, Load1: &load1, MemoryPressure: &pressure,
		MemoryAvailable: &available, MemoryTotal: &total, SwapOut: &swap}
	for _, d := range disks {
		r.Disks = append(r.Disks, hostload.Disk{Path: d, Free: 500 * gib, Total: 1000 * gib})
	}
	return r
}

// loadRig is a keeper on a real store: project far on host-a, project near on local, each with two workers.
type loadRig struct {
	t      *testing.T
	k      *hostLoads
	st     *store.Store
	clk    *clock.Manual
	live   *config.Live
	reader *loadReader
	// failWrites makes every commit fail while it is set.
	failWrites bool
	n          int
}

func loadConfig(load config.PlacementLoad) config.Config {
	return config.Config{Placement: config.Placement{Load: load},
		Hosts: map[string]config.Host{loadHost: {Name: loadHost, Address: loadAddress, Workdir: loadWorkdir, TunnelPort: 7421}},
		Projects: []config.Project{
			{Name: loadRemote, Loop: config.LoopFanin, Host: loadHost, Path: "/srv/clones/far", MaxParallel: 9},
			{Name: loadLocal, Loop: config.LoopFanin, Path: "/srv/near/repo", WorktreeDir: thTrees, MaxParallel: 2},
		}}
}

func newLoadRig(t *testing.T, load config.PlacementLoad) *loadRig {
	t.Helper()
	r := &loadRig{t: t, clk: clock.NewManual(time.Unix(1_800_000_000, 0)), live: config.NewLive(loadConfig(load)),
		reader: &loadReader{load1: idle}}
	r.st = storetest.OpenFile(t, storetest.Path(t), r.clk, func(int, string) error {
		if r.failWrites {
			return errWrite
		}
		return nil
	})
	r.restart()
	return r
}

// restart is a new keeper on the same store.
func (r *loadRig) restart() {
	r.t.Helper()
	k, err := newHostLoads(r.t.Context(), hostLoadDeps{Config: r.live, Store: r.st, Clock: r.clk, Reader: r.reader,
		Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		r.t.Fatal(err)
	}
	r.k = k
}

// reads gives the keeper one reading of host-a per load, 30 s apart.
func (r *loadRig) reads(loads ...float64) {
	for _, l := range loads {
		r.clk.Advance(hostload.ProbeInterval)
		r.k.Loaded(r.t.Context(), loadHost, reading(l, clonesDir, loadWorkdir), true)
	}
}

// run stores a run of a new task of project on host, started now.
func (r *loadRig) run(project, host string, state model.RunState) model.Task {
	r.t.Helper()
	r.n++
	k := model.Task{ID: model.TaskID(project + "-" + string(rune('a'+r.n))), Project: project, Title: "work", Shape: model.ShapePR}
	err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, k); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: sched.RunID(k.ID, 1), TaskID: k.ID, Number: 1, State: state,
			Worker: model.Worker{Host: host}})
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return k
}

// place asks for a start of task id of the project on host-a, answered with that host.
func (r *loadRig) place(id model.TaskID, class hostload.Class) (sched.Placement, error) {
	p, _ := r.live.Current().Project(loadRemote)
	return r.k.Watch(r.t.Context(), model.Task{ID: id, Project: loadRemote}, p, class,
		sched.Placement{Host: loadHost, Candidates: []sched.Candidate{{Host: loadHost}}})
}

// start asks for task id and books its first run when the answer lets it go.
func (r *loadRig) start(id model.TaskID, class hostload.Class) sched.Placement {
	r.t.Helper()
	at, err := r.place(id, class)
	if err != nil {
		r.t.Fatal(err)
	}
	r.k.Started(at.Host, sched.RunID(id, 1), r.clk.Now())
	return at
}

// events are the host_load events of the store.
func (r *loadRig) events() []model.Event {
	r.t.Helper()
	evs, err := r.st.EventsAfter(r.t.Context(), 0, 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []model.Event
	for _, e := range evs {
		if e.Type == model.EventHostLoad {
			out = append(out, e)
		}
	}
	return out
}

// moves are the state changes among the host_load events, as "was>is".
func (r *loadRig) moves() []string {
	var out []string
	for _, e := range r.events() {
		if e.Detail != model.DetailWouldHold {
			out = append(out, e.Attrs[model.AttrHost]+" "+e.Attrs[model.AttrLoadWas]+">"+e.Attrs[model.AttrLoadState])
		}
	}
	return out
}

func (r *loadRig) wantMoves(want ...string) {
	r.t.Helper()
	if d := cmp.Diff(want, r.moves()); d != "" {
		r.t.Errorf("host_load events (-want +got):\n%s", d)
	}
}

func (r *loadRig) wouldHold(host string) int64 {
	for _, h := range r.k.Metrics() {
		if h.Host == host {
			return h.WouldHold
		}
	}
	return -1
}

// see SCENARIOS LD-1: off reads no load for a start and writes no event; a reload to observe does both at once.
func TestLD1OffWatchesNothing(t *testing.T) {
	r := newLoadRig(t, config.PlacementOff)
	r.reads(busy)
	if at := r.start("t1", hostload.ClassOrdinary); at.WouldHold || at.Host != loadHost || at.Candidates[0].Reason.Kind != "" {
		t.Errorf("answer = %+v, want the project's host as it came", at)
	}
	r.k.step(t.Context())
	r.wantMoves()
	if n := r.wouldHold(loadHost); n != 0 {
		t.Errorf("would-hold count = %d, want 0", n)
	}
	if os, arch := r.k.Platform(loadHost); os != "darwin" || arch != "arm64" {
		t.Errorf("platform = %s/%s, want darwin/arm64 in every mode", os, arch)
	}
	r.live.Set(loadConfig(config.PlacementObserve))
	r.reads(busy)
	r.wantMoves("host-a unknown>full")
	if at := r.start("t2", hostload.ClassOrdinary); !at.WouldHold {
		t.Errorf("answer after the reload = %+v, want a would-hold", at)
	}
}

// see SCENARIOS LD-9: the start proceeds, one event and the counter record that it would be held.
func TestLD9ObserveRecordsTheWouldHold(t *testing.T) {
	for _, load := range []config.PlacementLoad{config.PlacementObserve, config.PlacementEnforce} {
		t.Run("LD-9_"+string(load), func(t *testing.T) {
			r := newLoadRig(t, load)
			r.reads(busy)
			if _, err := r.place("t1", hostload.ClassOrdinary); err != nil { // the question before the pick
				t.Fatal(err)
			}
			at := r.start("t1", hostload.ClassOrdinary)
			why := at.Candidates[0].Reason
			if at.Host != loadHost || !at.WouldHold || why.Kind != sched.PlaceFull || why.Verdict.Measure != model.HostMeasureLoad {
				t.Errorf("answer = %+v, want host-a, full by its load", at)
			}
			r.k.step(t.Context())
			r.k.step(t.Context())
			evs := slices.DeleteFunc(r.events(), func(e model.Event) bool { return e.Attrs[model.AttrHost] != loadHost })
			if len(evs) != 2 || evs[1].Detail != model.DetailWouldHold {
				t.Fatalf("events = %+v, want the change to full and one would-hold", evs)
			}
			got := evs[1]
			if got.Project != loadRemote || got.TaskID != "t1" || got.RunID != "t1-run-1" {
				t.Errorf("would-hold names %s, %s, %s; want the project, the task and the run", got.Project, got.TaskID, got.RunID)
			}
			want := model.Attrs{model.AttrHost: loadHost, model.AttrLoadWas: string(model.HostLoadFull),
				model.AttrLoadState: string(model.HostLoadFull), model.AttrMeasure: string(model.HostMeasureLoad),
				model.AttrValue: "1.25", model.AttrLimit: "1"}
			if d := cmp.Diff(want, got.Attrs); d != "" {
				t.Errorf("attrs (-want +got):\n%s", d)
			}
			if n := r.wouldHold(loadHost); n != 1 {
				t.Errorf("would-hold count = %d, want 1", n)
			}
		})
	}
}

// see SCENARIOS LD-9: a start on a host with room records nothing, and one on an unread host is a would-hold.
func TestLD9RoomAndUnknown(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	at := r.start("t1", hostload.ClassOrdinary)
	if !at.WouldHold || at.Candidates[0].Reason.Kind != sched.PlaceUnknown {
		t.Errorf("answer before a reading = %+v, want unknown", at)
	}
	r.reads(idle)
	if at := r.start("t2", hostload.ClassOrdinary); at.WouldHold || at.Candidates[0].Reason.Kind != "" {
		t.Errorf("answer with room = %+v, want no reason", at)
	}
	if n := r.wouldHold(loadHost); n != 1 {
		t.Errorf("would-hold count = %d, want 1", n)
	}
}

// see SCENARIOS LD-3: one event to full, one to room, none between.
func TestLD3OneEventPerChange(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.reads(idle, idle, busy, busy, idle)
	r.wantMoves("host-a unknown>room", "host-a room>full")
	r.reads(idle, idle)
	r.wantMoves("host-a unknown>room", "host-a room>full", "host-a full>room")
}

// see SCENARIOS LD-9: a change whose event cannot be written is written after the next reading.
func TestLD9AFailedEventIsTriedAgain(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.failWrites = true
	r.reads(busy)
	r.start("t1", hostload.ClassOrdinary)
	r.k.step(t.Context())
	r.wantMoves()
	if v := r.k.State(loadHost); v.State != model.HostLoadFull {
		t.Errorf("state = %+v, want full although the event was lost", v)
	}
	r.failWrites = false
	r.reads(busy)
	r.k.step(t.Context())
	if evs := r.events(); len(evs) == 0 || evs[len(evs)-1].Detail != model.DetailWouldHold {
		t.Errorf("events = %+v, want the would-hold written late", evs)
	}
	var far []string
	for _, m := range r.moves() {
		if strings.HasPrefix(m, loadHost) {
			far = append(far, m)
		}
	}
	if d := cmp.Diff([]string{"host-a unknown>full"}, far); d != "" {
		t.Errorf("changes of host-a (-want +got):\n%s", d)
	}
}

// see SCENARIOS LD-10: after a restart the host is unknown until its first reading and young runs are charged.
func TestLD10Restart(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.run(loadRemote, loadHost, model.RunWorking)
	r.clk.Advance(hostload.SettleTime)
	r.run(loadRemote, loadHost, model.RunWorking)
	r.run(loadRemote, loadHost, model.RunFailed)
	r.reads(busy, busy)
	r.restart()
	if v := r.k.State(loadHost); v.State != model.HostLoadUnknown || v.Reason == "" {
		t.Errorf("state after the restart = %+v, want unknown with a reason", v)
	}
	r.reads(idle)
	v := r.k.State(loadHost)
	if want := (idle + 2*2) / loadCores; v.State != model.HostLoadRoom || v.Value != want {
		t.Errorf("first reading = %+v, want room with both young runs charged: %v", v, want)
	}
	if err := r.st.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := newHostLoads(t.Context(), hostLoadDeps{Config: r.live, Store: r.st, Clock: r.clk, Reader: r.reader,
		Log: slog.New(slog.DiscardHandler)})
	if err == nil {
		t.Error("a keeper started without the runs of the store")
	}
}

// see SCENARIOS LD-9: an answer without a load, as an older build gives, is unknown and says so.
func TestLD9ProbeWithoutALoad(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.reads(idle)
	r.k.Loaded(t.Context(), loadHost, nil, true)
	if v := r.k.State(loadHost); v.State != model.HostLoadUnknown || v.Reason != noLoadText {
		t.Errorf("state = %+v, want unknown: %s", v, noLoadText)
	}
	r.wantMoves("host-a unknown>room", "host-a room>unknown")
	if at := r.start("t1", hostload.ClassOrdinary); at.Candidates[0].Reason.Verdict.Reason != noLoadText {
		t.Errorf("answer = %+v, want the reason %q", at, noLoadText)
	}
	r.reads(idle)
	if v := r.k.State(loadHost); v.State != model.HostLoadRoom {
		t.Errorf("state = %+v, want room again", v)
	}
}

// see SCENARIOS LD-9: a host that stops answering keeps its last reading until that is stale.
func TestLD9ASilentHostGoesStale(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.reads(idle)
	for range 3 {
		r.clk.Advance(hostload.ProbeInterval)
		r.k.Loaded(t.Context(), loadHost, nil, false)
	}
	r.wantMoves("host-a unknown>room")
	r.clk.Advance(hostload.ProbeInterval)
	r.k.Loaded(t.Context(), loadHost, nil, false)
	r.wantMoves("host-a unknown>room", "host-a room>unknown")
	for _, h := range r.k.Metrics() {
		if h.Host == loadHost && (h.LoadPerCore != nil || h.MemoryAvailable != nil || h.Full) {
			t.Errorf("metrics of a stale host = %+v, want no reading", h)
		}
	}
}

// see SCENARIOS LD-9: an answer the keeper cannot give is an error beside the host, and no would-hold.
func TestLD9KeeperWithoutAnAnswer(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.reads(busy)
	if err := r.st.Close(); err != nil {
		t.Fatal(err)
	}
	at, err := r.place("t1", hostload.ClassOrdinary)
	if err == nil || !strings.Contains(err.Error(), loadHost) || at.Host != loadHost || at.WouldHold {
		t.Errorf("answer = %+v, %v, want host-a beside an error that names it", at, err)
	}
	r.k.Started(at.Host, "t1-run-1", r.clk.Now())
	if n := r.wouldHold(loadHost); n != 0 {
		t.Errorf("would-hold count = %d, want 0", n)
	}
	r.reads(idle, idle)
	if v := r.k.State(loadHost); v.State != model.HostLoadRoom {
		t.Errorf("state = %+v, want the readings judged without the store", v)
	}
	r.live.Set(loadConfig(config.PlacementOff))
	if _, err := r.place("t1", hostload.ClassOrdinary); err != nil {
		t.Errorf("off asked the store: %v", err)
	}
}

// see SCENARIOS LD-9: the binding answer's start is charged at once, so the next one sees it.
func TestLD9StartsAreCharged(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.reads(idle)
	held := 0
	for i := range 8 {
		if r.start(model.TaskID("t"+string(rune('0'+i))), hostload.ClassOrdinary).WouldHold {
			held++
		}
	}
	if held != 1 {
		t.Errorf("%d of 8 starts would be held, want the eighth alone", held)
	}
}

// see SCENARIOS LD-9: a priority start passes a full host once per settling time, a handover uses the same pass.
func TestLD9PriorityPassIsNoWouldHold(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.reads(busy)
	if at := r.start("t1", hostload.ClassPriority); at.WouldHold {
		t.Errorf("first priority start = %+v, want it to pass", at)
	}
	if at := r.start("t2", hostload.ClassPriority); !at.WouldHold {
		t.Errorf("second priority start = %+v, want a would-hold", at)
	}
	r.clk.Advance(hostload.SettleTime)
	r.reads(busy)
	r.k.Started(loadHost, "t1-run-2", r.clk.Now())
	if at := r.start("t3", hostload.ClassPriority); !at.WouldHold {
		t.Errorf("priority start after a handover = %+v, want the pass used", at)
	}
	if n := r.wouldHold(loadHost); n != 2 {
		t.Errorf("would-hold count = %d, want 2: a handover is none", n)
	}
}

// see SCENARIOS LD-9: workers count on the host of their run, without one on their project's.
func TestLD9WorkersCountByTheHostOfTheRun(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.run(loadLocal, "", model.RunWorking)
	r.run(loadRemote, config.HostLocal, model.RunStalled)
	r.run(loadLocal, "", model.RunSucceeded)
	r.k.step(t.Context())
	v := r.k.State(config.HostLocal)
	if v.State != model.HostLoadFull || v.Measure != model.HostMeasureWorkers || v.Value != 2 || v.Limit != 2 {
		t.Errorf("local = %+v, want full with 2 of 2 workers", v)
	}
	cfg := loadConfig(config.PlacementObserve)
	cfg.LocalMaxWorkers = 3
	r.live.Set(cfg)
	if v := r.k.State(config.HostLocal); v.Measure == model.HostMeasureWorkers {
		t.Errorf("local after a reload of local_max_workers = %+v, want a free worker", v)
	}
	r.reads(idle)
	if v := r.k.State(loadHost); v.State != model.HostLoadRoom {
		t.Errorf("host-a = %+v, want room", v)
	}
}

// see SCENARIOS LD-9: fanind reads its own host at once and every 30 s, with the disks of the projects on it.
func TestLD9LocalIsReadInProcess(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	log := slog.New(slog.DiscardHandler)
	stepped := make(chan struct{})
	r.k.stepped = func() { stepped <- struct{}{} }
	stop := startHostLoads(t.Context(), newLoops(func(error) {}, log), r.k)
	<-stepped
	r.wantMoves("local unknown>room")
	r.reader.load1 = busy
	r.clk.Advance(hostload.ProbeInterval)
	<-stepped
	r.wantMoves("local unknown>room", "local room>full")
	r.start("t1", hostload.ClassOrdinary)
	<-stepped
	if evs := r.events(); evs[len(evs)-1].Detail != model.DetailWouldHold {
		t.Errorf("last event = %+v, want the would-hold without waiting for a tick", evs[len(evs)-1])
	}
	stop()
	if d := cmp.Diff([][]string{{thTrees}, {thTrees}}, r.reader.asked); d != "" {
		t.Errorf("asked disks (-want +got):\n%s", d)
	}
	if os, arch := r.k.Platform(config.HostLocal); os == "" || arch == "" {
		t.Errorf("platform of local = %q/%q, want fanind's own", os, arch)
	}
}

// see SCENARIOS LD-9: a host no project uses is read but changes nothing worth an event.
func TestLD9AnUnusedHostWritesNoEvent(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	cfg := loadConfig(config.PlacementObserve)
	cfg.Projects = cfg.Projects[1:]
	r.live.Set(cfg)
	r.reads(busy)
	r.k.step(t.Context())
	r.wantMoves("local unknown>room")
}

// see SCENARIOS LD-9: the monitor hands its probes to the keeper, and a daemon without one has no typed nil.
func TestLD9TheMonitorFeedsTheKeeper(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	log := slog.New(slog.DiscardHandler)
	hd := healthDeps(r.st, log, deps{clock: r.clk, loads: r.k})
	hd.Loaded(t.Context(), loadHost, reading(idle, clonesDir, loadWorkdir), true)
	r.wantMoves("host-a unknown>room")
	if loadWatch(r.k) == nil || loadWatch(nil) != nil || healthDeps(r.st, log, deps{clock: r.clk}).Loaded != nil {
		t.Error("the keeper is not wired, or a missing one is not nil")
	}
}
