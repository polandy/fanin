package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// spreadHarness lists hosts for alpha, each remote one wired, with the health of states; a host states lacks is not
// probed.
func spreadHarness(t *testing.T, hosts []string, states map[string]model.HostState) *harness {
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

func bothUp() map[string]model.HostState {
	return map[string]model.HostState{hostFar: model.HostUp, hostNext: model.HostUp}
}

// TestLD12TwoTasksOfOneProjectRunOnTwoHosts covers SCENARIOS LD-12: the new tasks of a project with several hosts
// are spread over them, and each run lives on the host its task got.
func TestLD12TwoTasksOfOneProjectRunOnTwoHosts(t *testing.T) {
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
		gate := make(chan struct{})
		h.pk.during = func() { <-gate }
		h.start()
		h.addTask(model.Task{ID: "a1", Title: "one"})
		h.addTask(model.Task{ID: "a2", Title: "two"})
		h.until(func() bool { return h.pk.calls() == 2 })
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
	for name, states := range map[string]map[string]model.HostState{
		"unreachable": {hostFar: model.HostUnreachable, hostNext: model.HostUp},
		"not_probed":  {hostNext: model.HostUp},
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
		h.addTask(model.Task{ID: "a1", Title: "one"})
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
		h.addTask(model.Task{ID: "a1", Title: "one"})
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
