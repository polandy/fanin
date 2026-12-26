package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

const (
	idleTwo   = "two"
	idleOther = "other"
	idleLabel = "gpu"
	idleMax   = 4
	idleFirst = "t-1"
)

var errQueue = errors.New("queue board gone")

// idleRig is a keeper on a real store whose idle watch reads fixed queues: far and two list host-a (4 places), near
// lists this host (2 places) and other lists no host-a.
type idleRig struct {
	*loadRig
	queues      map[string][]model.QueueEntry
	unpublished map[string]bool
	queueErr    error
	drains      *drain.State
	drainErr    error
	health      map[string]model.HostState
	logs        *bytes.Buffer
	runs        int
	// feed is the load1 host-a reads on each tick; nil sends no reading.
	feed *float64
}

func idleConfig(load config.PlacementLoad) config.Config {
	return config.Config{Placement: config.Placement{Load: load}, LocalMaxWorkers: 2,
		Hosts: map[string]config.Host{loadHost: {Name: loadHost, Address: loadAddress, Workdir: loadWorkdir, TunnelPort: 7421,
			MaxWorkers: idleMax}},
		Projects: []config.Project{
			{Name: loadRemote, Loop: config.LoopFanin, Host: loadHost, Path: "/srv/clones/far", MaxParallel: idleMax,
				NeedsRules: []config.NeedsRule{{Label: idleLabel, Needs: []string{idleLabel}}}},
			{Name: idleTwo, Loop: config.LoopFanin, Host: loadHost, Path: "/srv/clones/two", MaxParallel: idleMax},
			{Name: loadLocal, Loop: config.LoopFanin, Path: "/srv/near/repo", WorktreeDir: thTrees, MaxParallel: 2},
			{Name: idleOther, Loop: config.LoopFanin, Hosts: []string{"elsewhere"}, Path: "/srv/clones/other", MaxParallel: 2},
		}}
}

func newIdleRig(t *testing.T, load config.PlacementLoad) *idleRig {
	t.Helper()
	r := &idleRig{loadRig: newLoadRig(t, load), queues: map[string][]model.QueueEntry{}, unpublished: map[string]bool{},
		health: map[string]model.HostState{}, drains: drain.New()}
	r.live.Set(idleConfig(load))
	r.restartIdle()
	return r
}

// restartIdle is a new keeper on the same store with the idle watch on.
func (r *idleRig) restartIdle() {
	r.t.Helper()
	r.logs = &bytes.Buffer{}
	k, err := newHostLoads(r.t.Context(), hostLoadDeps{Config: r.live, Store: r.st, Clock: r.clk, Reader: r.reader,
		Log: slog.New(slog.NewTextHandler(r.logs, nil))})
	if err != nil {
		r.t.Fatal(err)
	}
	r.k = k
	errs := idleDepsOf(r.board, k, nil, r.healthOf, r.drains)
	errs.Queues = func() ([]model.ProjectQueue, error) {
		if r.queueErr != nil {
			return nil, r.queueErr
		}
		return r.board(), nil
	}
	held := errs.Held
	errs.Held = func(ctx context.Context) (bool, error) {
		if r.drainErr != nil {
			return false, r.drainErr
		}
		return held(ctx)
	}
	k.watchIdle(errs)
}

func (r *idleRig) board() []model.ProjectQueue {
	var out []model.ProjectQueue
	for _, p := range r.live.Current().Projects {
		if !r.unpublished[p.Name] {
			out = append(out, model.ProjectQueue{Project: p.Name, Entries: r.queues[p.Name]})
		}
	}
	return out
}

// healthOf probes host-a only; it is up unless health says otherwise.
func (r *idleRig) healthOf(host string) (model.HostHealth, bool) {
	if host != loadHost {
		return model.HostHealth{}, false
	}
	s, ok := r.health[host]
	if !ok {
		s = model.HostUp
	}
	return model.HostHealth{State: s}, true
}

// queue sets the queued tasks of project, each waiting since its index in minutes before the start, with w.
func (r *idleRig) queue(project string, w *model.Waiting, ids ...string) {
	r.queues[project] = nil
	for i, id := range ids {
		r.add(project, model.Task{ID: model.TaskID(id), CreatedAt: r.clk.Now().Add(time.Duration(i-100) * time.Minute)}, w)
	}
}

func (r *idleRig) add(project string, t model.Task, w *model.Waiting) {
	t.Project, t.State = project, model.TaskQueued
	r.queues[project] = append(r.queues[project], model.QueueEntry{Task: t, Wait: w})
}

// runOn stores a working run on host of a new task of far in state.
func (r *idleRig) runOn(host string, state model.TaskState) {
	r.t.Helper()
	r.runs++
	k := model.Task{ID: model.TaskID(fmt.Sprintf("busy-%d", r.runs)), Project: loadRemote, Title: "busy run", Shape: model.ShapePR,
		State: state}
	err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, k); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: sched.RunID(k.ID, 1), TaskID: k.ID, Number: 1, State: model.RunWorking,
			Worker: model.Worker{Host: host}})
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

// tick is one step of the keeper's loop, a probe interval after the last.
func (r *idleRig) tick() {
	r.clk.Advance(hostload.ProbeInterval)
	if r.feed != nil {
		r.k.Loaded(r.t.Context(), loadHost, reading(*r.feed, clonesDir, loadWorkdir), true)
	}
	r.k.step(r.t.Context())
}

// ticksFor steps the loop until d has passed.
func (r *idleRig) ticksFor(d time.Duration) {
	for end := r.clk.Now().Add(d); r.clk.Now().Before(end); {
		r.tick()
	}
}

// idles are the host_idle events of the store as "host state kind task free/waiting".
func (r *idleRig) idles() []string {
	r.t.Helper()
	evs, err := r.st.EventsAfter(r.t.Context(), 0, 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		if e.Type == model.EventHostIdle {
			a := e.Attrs
			out = append(out, strings.Join([]string{a[model.AttrHost], a[model.AttrHostIdleState], a[model.AttrKind],
				a[model.AttrIdleTask], a[model.AttrFree] + "/" + a[model.AttrWaiting]}, " "))
		}
	}
	return out
}

// sinces are the since attrs of the host_idle events.
func (r *idleRig) sinces() []string {
	r.t.Helper()
	evs, err := r.st.EventsAfter(r.t.Context(), 0, 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		if e.Type == model.EventHostIdle {
			out = append(out, e.Attrs[model.AttrIdleSince])
		}
	}
	return out
}

func (r *idleRig) wantIdles(want ...string) {
	r.t.Helper()
	if d := cmp.Diff(want, r.idles()); d != "" {
		r.t.Errorf("host_idle events (-want +got):\n%s", d)
	}
}

func (r *idleRig) idlePlaces(host string) int {
	for _, h := range r.k.Metrics() {
		if h.Host == host {
			return h.IdlePlaces
		}
	}
	return -1
}

// behind is the wait model.WaitingOf gives a queued task after root, whose state is state.
func behind(root model.TaskID, state model.TaskState) *model.Waiting {
	w, _ := model.WaitingOf(model.Task{ID: "x", State: model.TaskQueued, After: []model.TaskID{root}},
		model.WaitInput{Open: map[model.TaskID]model.Task{root: {ID: root, State: state}}})
	return &w
}

var pausedWait = &model.Waiting{Kind: model.WaitProjectPaused, Short: "project paused",
	Text: "project paused: resume it to start queued tasks"}

func since(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// see SCENARIOS LD-22: a host with 3 free places and waiting work is recorded as idle after 15 minutes, once, with the
// kind and root of the wait; the snapshot, the sentence and the metric name them.
func TestLD22HostIdleAfterFifteenMinutes(t *testing.T) {
	r := newIdleRig(t, config.PlacementOff)
	r.runOn(loadHost, model.TaskRunning)
	r.queue(idleTwo, behind(idleFirst, model.TaskRunning), "t-2", "t-3")
	r.tick()
	start := r.clk.Now()
	r.ticksFor(hostload.IdleAfter - hostload.ProbeInterval)
	if _, ok := r.k.Idle(loadHost); ok || r.idlePlaces(loadHost) != 0 || len(r.idles()) != 0 {
		t.Fatalf("idle before 15 minutes: events %q", r.idles())
	}
	r.tick()
	r.ticksFor(5 * time.Minute)
	r.wantIdles(loadHost + " idle predecessor t-1 3/2")
	if got := r.sinces(); len(got) != 1 || got[0] != since(start) {
		t.Errorf("since = %q, want %s", got, since(start))
	}
	got, ok := r.k.Idle(loadHost)
	want := "Host host-a: 3 of 4 places free for 20 min while 2 tasks wait. 2 stand behind t-1, which is running."
	if !ok || got.Sentence != want || got.Kind != string(model.WaitPredecessor) || got.Task != idleFirst ||
		got.Project != idleTwo || !got.Since.Equal(start) || got.Free != 3 || got.Waiting != 2 {
		t.Errorf("idle = %+v, %v; want the sentence %q", got, ok, want)
	}
	if n := r.idlePlaces(loadHost); n != 3 {
		t.Errorf("fanin_host_idle_places = %d, want 3", n)
	}
	if _, ok := r.k.Idle(config.HostLocal); ok {
		t.Error("this host is idle without waiting work")
	}
	if watchedIdle(nil, nil, nil, nil, nil) != nil || watchedIdle(r.k, nil, nil, nil, nil) == nil {
		t.Error("watchedIdle does not follow the keeper")
	}
}

// see SCENARIOS LD-23: of two projects on the host the key with more waiting tasks wins; a tie goes to the longer wait.
func TestLD23TwoProjectsTheBiggestCause(t *testing.T) {
	cases := []struct {
		name  string
		two   []string
		want  string
		older bool
	}{
		{"more tasks", []string{"t-2", "t-3"}, loadHost + " idle predecessor t-1 4/3", false},
		{"tie to the longer wait", []string{"t-2"}, loadHost + " idle project_paused  4/2", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newIdleRig(t, config.PlacementOff)
			at := r.clk.Now().Add(-time.Hour)
			if c.older {
				at = r.clk.Now().Add(-1000 * time.Hour)
			}
			r.add(loadRemote, model.Task{ID: "f-1", CreatedAt: at}, pausedWait)
			r.queue(idleTwo, behind(idleFirst, model.TaskGating), c.two...)
			r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
			r.wantIdles(c.want)
		})
	}
}

// see SCENARIOS LD-24: a host full by load, not up or at max_workers is never idle; with placement.load off its load
// is not read.
func TestLD24NoPlaceNoIdle(t *testing.T) {
	cases := []struct {
		name string
		load config.PlacementLoad
		set  func(*idleRig)
		want []string
	}{
		{"full by load", config.PlacementObserve, func(r *idleRig) { r.feed = new(busy) }, nil},
		{"no reading", config.PlacementObserve, func(*idleRig) {}, nil},
		{"not up", config.PlacementOff, func(r *idleRig) { r.health[loadHost] = model.HostUnreachable }, nil},
		{"at max_workers", config.PlacementOff, func(r *idleRig) {
			for range idleMax {
				r.runOn(loadHost, model.TaskRunning)
			}
		}, nil},
		{"room by load", config.PlacementObserve, func(r *idleRig) { r.feed = new(idle) }, []string{loadHost + " idle ready  4/1"}},
		{"off reads no load", config.PlacementOff, func(r *idleRig) { r.feed = new(busy) }, []string{loadHost + " idle ready  4/1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newIdleRig(t, c.load)
			r.queue(idleTwo, nil, idleFirst)
			c.set(r)
			r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
			if d := cmp.Diff(c.want, r.idles()); d != "" {
				t.Errorf("host_idle events (-want +got):\n%s", d)
			}
		})
	}
}

// see SCENARIOS LD-25: a run that gates or waits for the owner holds no place; a run stored without a host counts on
// this host, not on its project's.
func TestLD25WaitingRunsHoldNoPlace(t *testing.T) {
	r := newIdleRig(t, config.PlacementOff)
	r.runOn(loadHost, model.TaskRunning)
	r.runOn(loadHost, model.TaskGating)
	r.runOn(loadHost, model.TaskNeedsOwner)
	r.runOn("", model.TaskRunning)
	r.runOn("", model.TaskRunning)
	r.queue(idleTwo, nil, idleFirst)
	r.queue(loadLocal, nil, "n-1")
	r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
	r.wantIdles(loadHost + " idle ready  3/1")
}

// see SCENARIOS LD-26: work that may not run on the host does not make it idle: a project that does not list it, a
// missing label, a task kept elsewhere, a task that is not queued.
func TestLD26OnlyAllowedWorkCounts(t *testing.T) {
	cases := []struct {
		name    string
		project string
		task    model.Task
	}{
		{"project does not list it", idleOther, model.Task{ID: "o-1"}},
		{"label missing", loadRemote, model.Task{ID: "f-1", Labels: []string{idleLabel}}},
		{"kept elsewhere", idleTwo, model.Task{ID: idleFirst, Host: config.HostLocal}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newIdleRig(t, config.PlacementOff)
			r.add(c.project, c.task, nil)
			r.queues[idleTwo] = append(r.queues[idleTwo], model.QueueEntry{Task: model.Task{ID: "t-9", Project: idleTwo,
				State: model.TaskBacklog}})
			r.queue(loadLocal, nil, "n-1")
			r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
			r.wantIdles(config.HostLocal + " idle ready  2/1")
		})
	}
	t.Run("host_check not passed", func(t *testing.T) {
		r := newIdleRig(t, config.PlacementOff)
		cfg := r.live.Current()
		cfg.Projects[1].HostCheck = "make toolchain"
		r.live.Set(cfg)
		checks := &hostChecks{d: hostCheckDeps{Health: r.healthOf}, results: map[hostCheckKey]hostCheckResult{}}
		r.k.watchIdle(idleDepsOf(r.board, r.k, checks, r.healthOf, r.drains))
		r.queue(idleTwo, nil, idleFirst)
		r.queue(loadLocal, nil, "n-1")
		r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
		r.wantIdles(config.HostLocal + " idle ready  2/1")
	})
}

// see SCENARIOS LD-27: a new cause writes one event, a start that fills the last place one busy event, and a tick that
// changes nothing none; the busy event's since is the idle one's.
func TestLD27OneEventPerChange(t *testing.T) {
	r := newIdleRig(t, config.PlacementOff)
	r.queue(idleTwo, behind(idleFirst, model.TaskRunning), "t-2")
	r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
	r.queue(idleTwo, behind("t-5", model.TaskNeedsOwner), "t-2", "t-3")
	r.tick()
	r.tick()
	for range idleMax {
		r.runOn(loadHost, model.TaskRunning)
	}
	r.tick()
	r.tick()
	r.wantIdles(loadHost+" idle predecessor t-1 4/1", loadHost+" idle predecessor t-5 4/2",
		loadHost+" busy predecessor t-5 0/2")
	if s := r.sinces(); len(s) != 3 || s[0] != s[2] || s[1] != s[2] {
		t.Errorf("since = %q, want one stretch", s)
	}
	if _, ok := r.k.Idle(loadHost); ok || r.idlePlaces(loadHost) != 0 {
		t.Error("the busy host is still idle")
	}
}

// see SCENARIOS LD-28: a queued task without a wait gives the kind ready and a WARN line with its id.
func TestLD28ReadyIsAWarning(t *testing.T) {
	r := newIdleRig(t, config.PlacementOff)
	r.queue(idleTwo, nil, "t-7")
	r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
	r.wantIdles(loadHost + " idle ready  4/1")
	if logs := r.logs.String(); !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "task_id=t-7") {
		t.Errorf("logs = %s, want a WARN line naming t-7", logs)
	}
}

// see SCENARIOS LD-29: an unreadable queue, an unpublished queue or unreadable runs keep the last state; an unwritable
// event is written on the next tick; a restart inside the 15 minutes starts the count again.
func TestLD29FailClosed(t *testing.T) {
	t.Run("unreadable answers keep the state", func(t *testing.T) {
		r := newIdleRig(t, config.PlacementOff)
		r.queue(idleTwo, nil, idleFirst)
		r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
		r.queues[idleTwo] = nil
		r.queueErr = errQueue
		r.tick()
		r.queueErr = nil
		r.unpublished[idleTwo] = true
		r.tick()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r.clk.Advance(hostload.ProbeInterval)
		r.k.idleTick(ctx)
		if _, ok := r.k.Idle(loadHost); !ok {
			t.Error("an unreadable answer ended the idle state")
		}
		r.wantIdles(loadHost + " idle ready  4/1")
		logs := r.logs.String()
		for _, want := range []string{errQueue.Error(), errNoQueue.Error(), "read the live runs"} {
			if !strings.Contains(logs, want) {
				t.Errorf("logs lack %q:\n%s", want, logs)
			}
		}
		r.unpublished[idleTwo] = false
		r.tick()
		r.wantIdles(loadHost+" idle ready  4/1", loadHost+" busy ready  4/0")
	})
	t.Run("unwritable event is written next tick", func(t *testing.T) {
		r := newIdleRig(t, config.PlacementOff)
		r.queue(idleTwo, nil, idleFirst)
		r.tick()
		start := r.clk.Now()
		r.failWrites = true
		r.ticksFor(hostload.IdleAfter)
		if _, ok := r.k.Idle(loadHost); !ok || len(r.idles()) != 0 {
			t.Fatalf("idle = %v, events %q; want idle in memory and no event", ok, r.idles())
		}
		r.failWrites = false
		r.tick()
		r.wantIdles(loadHost + " idle ready  4/1")
		if s := r.sinces(); len(s) != 1 || s[0] != since(start) {
			t.Errorf("since = %q, want %s", s, since(start))
		}
	})
	t.Run("restart starts the count again", func(t *testing.T) {
		r := newIdleRig(t, config.PlacementOff)
		r.queue(idleTwo, nil, idleFirst)
		r.ticksFor(10 * time.Minute)
		r.restartIdle()
		r.ticksFor(10 * time.Minute)
		if len(r.idles()) != 0 {
			t.Fatalf("events %q after a restart inside 15 minutes", r.idles())
		}
		r.ticksFor(6 * time.Minute)
		r.wantIdles(loadHost + " idle ready  4/1")
	})
	t.Run("without queues the watch is off", func(t *testing.T) {
		r := newIdleRig(t, config.PlacementOff)
		r.k.watchIdle(idleDeps{})
		var nilKeeper *hostLoads
		nilKeeper.watchIdle(idleDeps{})
		r.queue(idleTwo, nil, idleFirst)
		r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
		if len(r.idles()) != 0 || r.logs.Len() != 0 {
			t.Errorf("events %q, logs %s without queues", r.idles(), r.logs)
		}
		if _, ok := r.k.Idle(loadHost); ok {
			t.Error("idle without queues")
		}
	})
}

// see SCENARIOS LD-27: a host that no loop: fanin project lists after a reload ends its stretch on the next tick: it
// leaves the snapshot and the metric at once, and its busy event is written once, on the first tick that can.
func TestLD27AHostLeavesTheWatch(t *testing.T) {
	r := newIdleRig(t, config.PlacementOff)
	r.queue(idleTwo, nil, idleFirst)
	r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
	cfg := r.live.Current()
	cfg.Projects = slices.DeleteFunc(slices.Clone(cfg.Projects), func(p config.Project) bool { return p.Host == loadHost })
	r.live.Set(cfg)
	r.failWrites = true
	r.tick()
	if _, ok := r.k.Idle(loadHost); ok || r.idlePlaces(loadHost) > 0 {
		t.Error("a host no project lists any more is still idle")
	}
	r.wantIdles(loadHost + " idle ready  4/1")
	r.failWrites = false
	r.tick()
	r.tick()
	r.wantIdles(loadHost+" idle ready  4/1", loadHost+" busy ready  0/0")
	if n := r.idlePlaces(loadHost); n > 0 {
		t.Errorf("fanin_host_idle_places = %d after the host left the watch, want none", n)
	}
}

// see SCENARIOS LD-24: while a drain or a deploy drain holds every start, no host is idle and a stretch ends; an
// unreadable drain keeps the last state.
func TestLD24ADrainHoldsTheStarts(t *testing.T) {
	cases := []struct {
		name string
		set  func(*idleRig)
	}{
		{"drain", func(r *idleRig) { r.drains.Start() }},
		{"deploy drain", func(r *idleRig) {
			err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.StartDeployDrain(ctx, time.Hour)
				return err
			})
			if err != nil {
				r.t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newIdleRig(t, config.PlacementOff)
			r.queue(idleTwo, nil, idleFirst)
			r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
			c.set(r)
			r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
			r.wantIdles(loadHost+" idle ready  4/1", loadHost+" busy ready  4/1")
			if _, ok := r.k.Idle(loadHost); ok {
				t.Error("a host is idle while a drain holds every start")
			}
		})
	}
	t.Run("unreadable drain", func(t *testing.T) {
		r := newIdleRig(t, config.PlacementOff)
		r.queue(idleTwo, nil, idleFirst)
		r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
		r.drainErr = errQueue
		r.tick()
		if _, ok := r.k.Idle(loadHost); !ok || !strings.Contains(r.logs.String(), "read the drains") {
			t.Errorf("an unreadable drain moved the state; logs %s", r.logs)
		}
		r.wantIdles(loadHost + " idle ready  4/1")
	})
}

// see SCENARIOS LD-26: a task that continues a branch whose open worktree is on another host of its project is that
// host's work, not this one's.
func TestLD26AWorktreeKeepsTheBranch(t *testing.T) {
	r := newIdleRig(t, config.PlacementOff)
	cfg := r.live.Current()
	cfg.Projects = slices.Clone(cfg.Projects)
	cfg.Projects[1].Host, cfg.Projects[1].Hosts = "", []string{loadHost, config.HostLocal}
	r.live.Set(cfg)
	old := model.Task{ID: "t-0", Project: idleTwo, Title: "old", Shape: model.ShapePR, State: model.TaskDone}
	err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, old); err != nil {
			return err
		}
		if err := tx.PlaceTask(ctx, old.ID, config.HostLocal); err != nil {
			return err
		}
		return tx.SetTaskBranch(ctx, old.ID, ghHeadBranch)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.RegisterResource(t.Context(), model.Resource{Kind: model.ResourceWorktree, Locator: "/srv/trees/t-0",
		Project: idleTwo, TaskID: old.ID}); err != nil {
		t.Fatal(err)
	}
	r.add(idleTwo, model.Task{ID: idleFirst, Branch: ghHeadBranch}, nil)
	r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
	r.wantIdles(config.HostLocal + " idle ready  2/1")
}

// see SCENARIOS LD-27: a new stretch after a busy event that could not be written is recorded with its own since.
func TestLD27ANewStretchAfterAnUnwrittenBusy(t *testing.T) {
	r := newIdleRig(t, config.PlacementOff)
	r.queue(idleTwo, nil, idleFirst)
	r.ticksFor(hostload.IdleAfter + hostload.ProbeInterval)
	r.queue(idleTwo, nil)
	r.failWrites = true
	r.tick()
	r.queue(idleTwo, nil, idleFirst)
	r.tick()
	start := r.clk.Now()
	r.ticksFor(hostload.IdleAfter)
	r.failWrites = false
	r.tick()
	if s := r.sinces(); len(s) != 2 || s[1] != since(start) {
		t.Errorf("since = %q, want a second event since %s", s, since(start))
	}
}
