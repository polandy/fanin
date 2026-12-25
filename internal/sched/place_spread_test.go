package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// spreadHarness lists hosts for alpha, each remote one wired, with the health of states; a host states lacks is not
// probed. edit changes alpha before the scheduler reads it.
func spreadHarness(t *testing.T, hosts []string, states map[string]model.HostState,
	edit ...func(*config.Project)) *harness {
	t.Helper()
	cfg := testConfig()
	cfg.Hosts = map[string]config.Host{}
	remotes, wired := map[string]RemoteHost{}, map[string]bool{}
	for _, name := range hosts {
		if name == config.HostLocal {
			continue
		}
		cfg.Hosts[name] = config.Host{Name: name, Address: "w@" + name + ".example.org"}
		remotes[name] = RemoteHost{FS: &fakeHost{}, FaninPath: testFanin, Workdir: testWorkdir, TunnelPort: testTunnel}
		wired[name] = true
	}
	p := &cfg.Projects[0]
	p.Host, p.Hosts, p.WorkerRuntime, p.MaxParallel = hosts[0], hosts, config.WorkerRuntimeHC, 4
	for _, e := range edit {
		e(p)
	}
	h := newHarness(t, cfg)
	h.files = Files{Dir: t.TempDir(), DaemonURL: testDaemonURL, Remotes: remotes}
	h.remoteHosts, h.baseFeed = wired, &fakeFeed{}
	h.far = &fakeHosts{states: states}
	h.withOwner()
	return h
}

// setHost moves host to state and wakes the loop with the host_state event, as the monitor does.
func (h *harness) setHost(host string, state model.HostState) {
	h.t.Helper()
	h.far.mu.Lock()
	was := h.far.states[host]
	h.far.states[host] = state
	h.far.mu.Unlock()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHostState, Attrs: model.Attrs{model.AttrHost: host,
			model.AttrHostWas: string(was), model.AttrHostState: string(state)}})
		return err
	})
	h.quiet()
}

// hostsOf are the hosts the tasks of ids keep, in the order of ids.
func (h *harness) hostsOf(ids ...model.TaskID) []string {
	h.t.Helper()
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, h.task(id).Host)
	}
	return out
}

// pickTask is a task the picker is asked for.
func pickTask(id model.TaskID) model.Task { return model.Task{ID: id, Title: "task " + string(id)} }

func bothUp() map[string]model.HostState {
	return map[string]model.HostState{hostFar: model.HostUp, hostNext: model.HostUp}
}

// TestLD12TwoTasksOfOneProjectRunOnTwoHosts covers SCENARIOS LD-12: the new tasks of a project with several hosts
// are spread over them, and each run lives on the host its task got.
func TestLD12TwoTasksOfOneProjectRunOnTwoHosts(t *testing.T) {
	parallel(t)
	t.Run("LD-12_two_tasks_start_on_two_hosts_and_the_third_on_the_first_again", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
		h.start()
		r1 := h.startOwner("a1")
		r2 := h.startOwner("a2")
		r3 := h.startOwner("a3")
		if diff := cmp.Diff([]string{hostFar, hostNext, hostFar}, h.hostsOf("a1", "a2", "a3")); diff != "" {
			t.Errorf("hosts of the tasks (-want +got):\n%s", diff)
		}
		runs := []string{r1.Worker.Host, r2.Worker.Host, r3.Worker.Host}
		if diff := cmp.Diff([]string{hostFar, hostNext, hostFar}, runs); diff != "" {
			t.Errorf("hosts of the runs (-want +got):\n%s", diff)
		}
		specs := []string{h.startSpec(AgentName("a1", 1)).Host, h.startSpec(AgentName("a2", 1)).Host}
		if diff := cmp.Diff([]string{hostFar, hostNext}, specs); diff != "" {
			t.Errorf("hosts the workers were started on (-want +got):\n%s", diff)
		}
		var far, next int
		for _, o := range h.wt.touched() {
			switch {
			case strings.HasSuffix(o, " on "+hostFar):
				far++
			case strings.HasSuffix(o, " on "+hostNext):
				next++
			default:
				t.Errorf("worktree step %q, want every one on a listed host", o)
			}
		}
		if far == 0 || next == 0 {
			t.Errorf("worktree steps on %s: %d, on %s: %d; want some on each", hostFar, far, hostNext, next)
		}
	})
	t.Run("LD-12_the_control_host_in_the_list_takes_its_share", func(t *testing.T) {
		h := spreadHarness(t, []string{config.HostLocal, hostFar}, map[string]model.HostState{hostFar: model.HostUp})
		h.start()
		h.startOwner("a1")
		h.startOwner("a2")
		if diff := cmp.Diff([]string{config.HostLocal, hostFar}, h.hostsOf("a1", "a2")); diff != "" {
			t.Errorf("hosts of the tasks (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-12_a_later_run_of_a_task_stays_on_its_host_whatever_the_spread_says", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
		h.start()
		h.startOwner("a1")
		r2 := h.startOwner("a2")
		h.requeue(r2)
		h.until(h.runIn(RunID("a2", 2), model.RunWorking))
		if got := h.run(RunID("a2", 2)).Worker.Host; got != hostNext || h.task("a2").Host != hostNext {
			t.Errorf("second run of a2 on %q, task on %q; want both on %s", got, h.task("a2").Host, hostNext)
		}
	})
	t.Run("LD-12_picked_tasks_whose_pickers_still_run_count_on_their_hosts", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
		gate, picking := make(chan struct{}), make(chan struct{}, 2)
		h.pk.during = func() {
			picking <- struct{}{}
			<-gate
		}
		h.start()
		h.addTask(pickTask("a1"))
		h.addTask(pickTask("a2"))
		<-picking
		<-picking
		close(gate)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if diff := cmp.Diff([]string{hostFar, hostNext}, h.hostsOf("a1", "a2")); diff != "" {
			t.Errorf("hosts of the tasks (-want +got):\n%s", diff)
		}
	})
}

// TestLD12OneHostDownNeverStopsTheProject covers SCENARIOS LD-12.
func TestLD12OneHostDownNeverStopsTheProject(t *testing.T) {
	parallel(t)
	for name, states := range map[string]map[string]model.HostState{
		"is_down":    {hostFar: model.HostUnreachable, hostNext: model.HostUp},
		"not_probed": {hostNext: model.HostUp},
	} {
		t.Run("LD-12_the_first_host_"+name, func(t *testing.T) {
			h := spreadHarness(t, []string{hostFar, hostNext}, states)
			h.start()
			h.startOwner("a1")
			h.startOwner("a2")
			h.quiet()
			if diff := cmp.Diff([]string{hostNext, hostNext}, h.hostsOf("a1", "a2")); diff != "" {
				t.Errorf("hosts of the tasks (-want +got):\n%s", diff)
			}
			if got := append(h.hostWaits("a1"), h.hostWaits("a2")...); len(got) != 0 {
				t.Errorf("host waits %v, want none: one host is up", got)
			}
		})
	}
}

// TestLD17NoHostUpHoldsTheProject covers SCENARIOS LD-17: only when none of its hosts is up does a project wait.
func TestLD17NoHostUpHoldsTheProject(t *testing.T) {
	parallel(t)
	t.Run("LD-17_the_task_waits_with_a_reason_per_host_and_starts_once_one_is_up", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext},
			map[string]model.HostState{hostFar: model.HostUnreachable, hostNext: model.HostTunnelDown})
		h.start()
		h.addTask(ownerTask("a1"))
		h.quiet()
		want := "host " + hostFar + " unreachable; host " + hostNext + " tunnel_down"
		if diff := cmp.Diff([]string{want}, h.hostWaits("a1")); diff != "" {
			t.Errorf("waits of a1 (-want +got):\n%s", diff)
		}
		if got := h.task("a1"); got.Host != "" || got.State != model.TaskQueued || len(h.runs("a1")) != 0 {
			t.Fatalf("a1 = %s on %q with %d runs, want queued without a host or a run", got.State, got.Host, len(h.runs("a1")))
		}
		h.setHost(hostNext, model.HostUp)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.task("a1").Host; got != hostNext {
			t.Errorf("a1 started on %q, want %s", got, hostNext)
		}
	})
	t.Run("LD-17_the_last_host_that_goes_down_during_the_pick_gets_no_run", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext},
			map[string]model.HostState{hostFar: model.HostUp, hostNext: model.HostUnreachable})
		h.pk.during = func() {
			h.far.mu.Lock()
			defer h.far.mu.Unlock()
			h.far.states[hostFar] = model.HostUnreachable
		}
		h.start()
		h.addTask(pickTask("a1"))
		h.until(func() bool { return strings.Contains(h.logs.String(), "the picked task waits for the host") })
		h.quiet()
		if got := h.task("a1"); got.Host != "" || got.State != model.TaskQueued || len(h.runs("a1")) != 0 {
			t.Errorf("a1 = %s on %q with %d runs, want queued without a host or a run", got.State, got.Host, len(h.runs("a1")))
		}
		if got := len(h.wt.prepared()); got != 0 {
			t.Errorf("%d worktrees prepared, want none", got)
		}
	})
	t.Run("LD-17_a_host_that_goes_down_during_the_pick_hands_the_task_to_another", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
		h.pk.during = func() {
			h.far.mu.Lock()
			defer h.far.mu.Unlock()
			h.far.states[hostFar] = model.HostUnreachable
		}
		h.start()
		h.addTask(pickTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.task("a1").Host; got != hostNext {
			t.Errorf("a1 started on %q, want %s: %s went down during the pick", got, hostNext, hostFar)
		}
	})
}

// TestLD12EveryListedHostMustBeWired covers SCENARIOS LD-12: a listed host fanind did not wire refuses the start of
// fanind, whichever place it has in the list.
func TestLD12EveryListedHostMustBeWired(t *testing.T) {
	cfg := testConfig()
	cfg.Hosts = map[string]config.Host{hostFar: {Name: hostFar}, hostNext: {Name: hostNext}}
	cfg.Projects[0].Host, cfg.Projects[0].Hosts = hostFar, []string{hostFar, hostNext}
	d := requiredDeps(t, cfg)
	d.RemoteHosts = map[string]bool{hostFar: true}
	_, err := New(d)
	if err == nil || !strings.Contains(err.Error(), hostNext) {
		t.Fatalf("New = %v, want the unwired host %s refused", err, hostNext)
	}
	d.RemoteHosts[hostNext] = true
	if _, err := New(d); err != nil {
		t.Errorf("New = %v, want both wired hosts accepted", err)
	}
}

// TestLD12TheTempSweepListsEveryListedHost covers SCENARIOS LD-12.
func TestLD12TheTempSweepListsEveryListedHost(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
	h.start()
	var got []string
	h.onLoop(func(ctx context.Context) { got = h.s.tempHosts(ctx) })
	if diff := cmp.Diff([]string{hostFar, config.HostLocal, hostNext}, got); diff != "" {
		t.Errorf("hosts of the temp sweep (-want +got):\n%s", diff)
	}
}

// placeOf asks the scheduler's placement for a start of task on the loop.
func (h *harness) placeOf(task model.Task) (Placement, error) {
	h.t.Helper()
	return h.placeAs(task, hostload.ClassOrdinary)
}

// placeAs is placeOf for a start of class.
func (h *harness) placeAs(task model.Task, class hostload.Class) (Placement, error) {
	h.t.Helper()
	var at Placement
	var err error
	h.onLoop(func(ctx context.Context) {
		at, err = h.s.d.Placer.Place(ctx, task, h.alpha(), class)
	})
	return at, err
}

// errNoMirror is what a fake HostMirror answers for a host without a mirror.
var errNoMirror = errors.New("no mirror of the project; run git clone --bare once")

// TestLD13LeastLoaded covers SCENARIOS LD-13: the fewest live workers for the size of the host, list order on a tie.
func TestLD13LeastLoaded(t *testing.T) {
	cores := func(known map[string]int) func(string) (int, bool) {
		return func(h string) (int, bool) { n, ok := known[h]; return n, ok }
	}
	hosts := []string{hostFar, hostNext, config.HostLocal}
	for _, tc := range []struct {
		name  string
		live  map[string]int
		cores func(string) (int, bool)
		want  string
	}{
		{"no_worker_anywhere_takes_the_first", nil, nil, hostFar},
		{"the_fewest_workers_win", map[string]int{hostFar: 2, hostNext: 1, config.HostLocal: 3}, nil, hostNext},
		{"a_tie_takes_the_earlier_host", map[string]int{hostFar: 2, hostNext: 1, config.HostLocal: 1}, nil, hostNext},
		{"more_workers_on_more_cores_can_be_fewer", map[string]int{hostFar: 1, hostNext: 3, config.HostLocal: 2},
			cores(map[string]int{hostFar: 4, hostNext: 16, config.HostLocal: 8}), hostNext},
		{"a_tie_by_cores_takes_the_earlier_host", map[string]int{hostFar: 1, hostNext: 4, config.HostLocal: 2},
			cores(map[string]int{hostFar: 4, hostNext: 16, config.HostLocal: 8}), hostFar},
		{"cores_unknown_for_one_host_count_plainly", map[string]int{hostFar: 1, hostNext: 3, config.HostLocal: 2},
			cores(map[string]int{hostFar: 4, hostNext: 16}), hostFar},
		{"zero_cores_are_unknown", map[string]int{hostFar: 1, hostNext: 3, config.HostLocal: 2},
			cores(map[string]int{hostFar: 4, hostNext: 16, config.HostLocal: 0}), hostFar},
	} {
		t.Run("LD-13_"+tc.name, func(t *testing.T) {
			if got := leastLoaded(hosts, tc.live, tc.cores); got != tc.want {
				t.Errorf("leastLoaded = %s, want %s", got, tc.want)
			}
		})
	}
}

// TestLD13TheSpreadWeighsTheWorkersByTheCores covers SCENARIOS LD-13 through the scheduler.
func TestLD13TheSpreadWeighsTheWorkersByTheCores(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
	h.hostCores = func(host string) (int, bool) {
		n, ok := map[string]int{hostFar: 4, hostNext: 8}[host]
		return n, ok
	}
	h.start()
	for _, id := range []model.TaskID{"a1", "a2", "a3", "a4"} {
		h.startOwner(id)
	}
	if diff := cmp.Diff([]string{hostFar, hostNext, hostNext, hostFar}, h.hostsOf("a1", "a2", "a3", "a4")); diff != "" {
		t.Errorf("hosts of the tasks (-want +got):\n%s", diff)
	}
}

// TestLD13TheAnswerNamesEveryHost covers SCENARIOS LD-13: what the spread answers and why it left a host out.
func TestLD13TheAnswerNamesEveryHost(t *testing.T) {
	parallel(t)
	free := model.Task{ID: "n1", Project: projAlpha, Title: "new"}
	t.Run("LD-13_a_host_with_more_workers_is_not_the_best", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
		h.start()
		h.startOwner("a1")
		got, err := h.placeOf(free)
		if err != nil {
			t.Fatal(err)
		}
		want := Placement{Host: hostNext, Candidates: []Candidate{
			{Host: hostFar, Reason: PlaceReason{Kind: PlaceNotBest, Text: "far has 1 live, next has 0"}}, {Host: hostNext}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("placement (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-13_a_task_in_its_pick_counts_on_its_host", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
		h.start()
		h.onLoop(func(context.Context) { h.s.picking["zz"] = reservation{project: projAlpha, slot: 3, host: hostFar} })
		got, err := h.placeOf(free)
		h.onLoop(func(context.Context) { delete(h.s.picking, "zz") })
		if err != nil || got.Host != hostNext {
			t.Errorf("placement = %+v, %v; want %s: a pick runs for %s", got, err, hostNext, hostFar)
		}
	})
	t.Run("LD-14_a_task_with_a_host_stays_there", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, map[string]model.HostState{hostFar: model.HostUp})
		h.start()
		kept := free
		kept.Host = hostNext
		got, err := h.placeOf(kept)
		if err != nil {
			t.Fatal(err)
		}
		want := Placement{Host: hostNext, Candidates: []Candidate{
			{Host: hostFar, Reason: PlaceReason{Kind: PlaceKept, Text: hostNext}}, {Host: hostNext}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("placement (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-17_a_host_that_is_not_up_or_has_no_mirror_is_left_out", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext, config.HostLocal},
			map[string]model.HostState{hostFar: model.HostTunnelDown, hostNext: model.HostUp})
		h.hostMirror = func(_ config.Project, host string) error {
			if host == hostNext {
				return errNoMirror
			}
			return nil
		}
		h.start()
		got, err := h.placeOf(free)
		if err != nil {
			t.Fatal(err)
		}
		want := Placement{Host: config.HostLocal, Candidates: []Candidate{
			{Host: hostFar, Reason: PlaceReason{Kind: PlaceNotUp, Text: "host far tunnel_down", State: model.HostTunnelDown}},
			{Host: hostNext, Reason: PlaceReason{Kind: PlaceNoMirror, Text: "host next: " + errNoMirror.Error()}},
			{Host: config.HostLocal}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("placement (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-17_a_worker_kind_of_the_control_host_goes_to_no_other", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, config.HostLocal}, map[string]model.HostState{hostFar: model.HostUp})
		h.start()
		oc := free
		oc.WorkerKind = intake.KindOpencode
		got, err := h.placeOf(oc)
		if err != nil {
			t.Fatal(err)
		}
		want := Placement{Host: config.HostLocal, Candidates: []Candidate{
			{Host: hostFar, Reason: PlaceReason{Kind: PlaceWorkerKind, Text: "host far runs no opencode worker"}},
			{Host: config.HostLocal}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("placement (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-17_workers_that_cannot_be_counted_are_an_error_and_no_host", func(t *testing.T) {
		h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
		h.start()
		h.quiet()
		var got Placement
		var err error
		h.onLoop(func(ctx context.Context) {
			restore := h.renamed("tasks")
			defer restore()
			clear(h.s.views)
			got, err = h.s.d.Placer.Place(ctx, free, h.alpha(), hostload.ClassOrdinary)
		})
		if err == nil || got.Host != "" || !strings.Contains(err.Error(), "count the live workers of project "+projAlpha) {
			t.Errorf("placement = %+v, %v; want no host and the failed count named", got, err)
		}
	})
}

// TestLD17NoHostAllowedKeepsTheTaskQueued covers SCENARIOS LD-17: a task no host may take waits with the reason of
// each host, and starts once one may.
func TestLD17NoHostAllowedKeepsTheTaskQueued(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
	missing := map[string]bool{hostFar: true, hostNext: true}
	h.hostMirror = func(_ config.Project, host string) error {
		h.far.mu.Lock()
		defer h.far.mu.Unlock()
		if missing[host] {
			return errNoMirror
		}
		return nil
	}
	h.start()
	h.addTask(ownerTask("a1"))
	h.quiet()
	if got := h.task("a1"); got.Host != "" || got.State != model.TaskQueued || len(h.runs("a1")) != 0 {
		t.Fatalf("a1 = %s on %q with %d runs, want queued without a host or a run", got.State, got.Host, len(h.runs("a1")))
	}
	var down map[model.TaskID]model.HostWait
	var err error
	h.onLoop(func(ctx context.Context) {
		_, down, err = h.s.readyInput(ctx, h.alpha(), []model.Task{h.task("a1")})
	})
	if err != nil {
		t.Fatal(err)
	}
	want := model.HostWait{Short: "host far: " + errNoMirror.Error() + "; host next: " + errNoMirror.Error(),
		Text: "waits: host far: " + errNoMirror.Error() + ", host next: " + errNoMirror.Error()}
	if down["a1"] != want {
		t.Errorf("why a1 waits = %+v, want %+v", down["a1"], want)
	}
	h.far.mu.Lock()
	missing[hostFar] = false
	h.far.mu.Unlock()
	h.quiet()
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	if got := h.task("a1").Host; got != hostFar {
		t.Errorf("a1 started on %q, want %s: %s still has no mirror", got, hostFar, hostNext)
	}
}

// TestLD17TheFirstHostsMirrorIsNeededForEveryHost covers SCENARIOS LD-17: fanind reads a project through the mirror of
// its first host, so without it no host takes a task, the control host included.
func TestLD17TheFirstHostsMirrorIsNeededForEveryHost(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, config.HostLocal, hostNext}, bothUp())
	h.hostMirror = func(_ config.Project, host string) error {
		if host == hostFar {
			return errNoMirror
		}
		return nil
	}
	h.start()
	h.quiet()
	got, err := h.placeOf(model.Task{ID: "a1"})
	if err != nil {
		t.Fatal(err)
	}
	first := "the project's first host far: " + errNoMirror.Error()
	want := Placement{Candidates: []Candidate{
		{Host: hostFar, Reason: PlaceReason{Kind: PlaceNoMirror, Text: "host far: " + errNoMirror.Error()}},
		{Host: config.HostLocal, Reason: PlaceReason{Kind: PlaceNoMirror, Text: first}},
		{Host: hostNext, Reason: PlaceReason{Kind: PlaceNoMirror, Text: first}}}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("placement (-want +got):\n%s", diff)
	}
}

// TestLD13AQuotaFallbackToOpencodeStaysOnTheControlHost covers SCENARIOS LD-13: the kind the next run starts with
// decides, not the task's own.
func TestLD13AQuotaFallbackToOpencodeStaysOnTheControlHost(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, config.HostLocal}, map[string]model.HostState{hostFar: model.HostUp})
	h.start()
	h.quiet()
	h.onLoop(func(context.Context) {
		h.s.quota.plan.fallback = map[model.TaskID]config.QuotaCandidate{"a1": {Kind: intake.KindOpencode}}
	})
	got, err := h.placeOf(model.Task{ID: "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != config.HostLocal || got.Candidates[0].Reason.Kind != PlaceWorkerKind {
		t.Errorf("placement = %+v, want %s and %s refused as %s", got, config.HostLocal, hostFar, PlaceWorkerKind)
	}
}

// TestLD12AProjectWithoutTasksIsHeldOnlyWithNoHostUp covers SCENARIOS LD-12 and LD-17.
func TestLD12AProjectWithoutTasksIsHeldOnlyWithNoHostUp(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name   string
		states map[string]model.HostState
		want   bool
	}{
		{"LD-12_the_first_host_down", map[string]model.HostState{hostFar: model.HostUnreachable, hostNext: model.HostUp}, false},
		{"LD-17_both_down", map[string]model.HostState{hostFar: model.HostUnreachable, hostNext: model.HostTunnelDown}, true},
		{"LD-17_neither_probed", map[string]model.HostState{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := spreadHarness(t, []string{hostFar, hostNext}, tc.states)
			h.start()
			h.quiet()
			var held bool
			var err error
			h.onLoop(func(ctx context.Context) { held, err = h.s.d.hostsHold(ctx, h.alpha(), nil) })
			if err != nil || held != tc.want {
				t.Errorf("hostsHold = %v, %v; want %v", held, err, tc.want)
			}
		})
	}
}

// TestLD17ATaskNoHostTakesSpendsNoPicker covers SCENARIOS LD-17.
func TestLD17ATaskNoHostTakesSpendsNoPicker(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
	h.hostMirror = func(config.Project, string) error { return errNoMirror }
	h.start()
	h.addTask(pickTask("a1"))
	h.until(func() bool { return len(h.waitsOf("a1", model.WaitHostFull)) > 0 })
	h.quiet()
	if got := h.pk.calls(); got != 0 || len(h.runs("a1")) != 0 {
		t.Errorf("%d picker calls and %d runs, want none while no host takes the task", got, len(h.runs("a1")))
	}
}

// TestVF62AMaintainTaskStaysOnTheControlHost pins the maintain task of a verify skill (see SCENARIOS VF-62): its
// run writes its evidence where the verify run does, so no worker host takes it, while an ordinary task still spreads.
func TestVF62AMaintainTaskStaysOnTheControlHost(t *testing.T) {
	h := spreadHarness(t, []string{config.HostLocal, hostFar}, map[string]model.HostState{hostFar: model.HostUp},
		func(p *config.Project) { p.VerifyRun = &config.VerifyRun{Skill: testVerifySkill} })
	h.start()
	h.startOwner("a1")
	free := model.Task{ID: "n1", Project: projAlpha, Title: "skill upkeep"}
	got, err := h.placeOf(free)
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != hostFar {
		t.Fatalf("an ordinary task goes to %q, want %s: the control host has the one live worker", got.Host, hostFar)
	}
	free.Labels = []string{model.LabelVerifyMaintain}
	got, err = h.placeOf(free)
	if err != nil {
		t.Fatal(err)
	}
	want := Placement{Host: config.HostLocal, Candidates: []Candidate{{Host: config.HostLocal},
		{Host: hostFar, Reason: PlaceReason{Kind: PlaceVerifyMaintain, Text: "host far: a verify-maintain task runs on the control host"}}}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("placement (-want +got):\n%s", diff)
	}
}
