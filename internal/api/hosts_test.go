package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	hostBox   = "box"
	hostSpare = "spare"
	hostLocal = "local"
	warnSlow  = "herdr unreachable: ssh timed out"
)

// flipFleet answers with hosts; set swaps the answer between two snapshots.
type flipFleet struct {
	mu    sync.Mutex
	hosts []wire.Host
}

func (f *flipFleet) Hosts(context.Context) ([]wire.Host, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hosts, nil
}

func (f *flipFleet) set(hosts []wire.Host) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts = hosts
}

func newHostEnv(t *testing.T, fleet Fleet, placement []ProjectPlacement) *env {
	t.Helper()
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clk, Registry: reg, Projects: fixed(configured),
		Fleet: fleet, Placement: fixed(placement)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{st: st, clk: clk, srv: srv, reg: reg}
}

// fillHostRuns stores one task per run: alpha's live run on nuc (alpha moved to box since), beta's live run on box,
// a finished gamma run on nuc and a gamma run that has not started.
func fillHostRuns(t *testing.T, e *env) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		for _, r := range []struct {
			task, project, host string
			state               model.RunState
		}{
			{"ta", projAlpha, hostNUC, model.RunWorking},
			{"tb", projBeta, hostBox, model.RunStalled},
			{"tg", projGamma, hostNUC, model.RunSucceeded},
			{"tn", projGamma, "", model.RunStarting},
		} {
			if err := tx.CreateTask(ctx, model.Task{ID: model.TaskID(r.task), Project: r.project, Title: r.task,
				Shape: model.ShapePR}); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, model.Run{ID: model.RunID(r.task + "-r1"), TaskID: model.TaskID(r.task), Number: 1,
				Token: model.Token("tok-" + r.task), State: r.state, Worker: model.Worker{Host: r.host}}); err != nil {
				return err
			}
		}
		return nil
	})
}

// hostPlacement puts gamma on nuc and alpha (moved from nuc) and beta on box; spare has no project.
var hostPlacement = []ProjectPlacement{
	{Project: projGamma, Host: hostNUC, MaxParallel: 3},
	{Project: projAlpha, Host: hostBox, MaxParallel: 2},
	{Project: projBeta, Host: hostBox, MaxParallel: 1},
}

// TestHostLoad covers the capacity and used slots per host (see SCENARIOS UI-9, extends ST-3).
func TestHostLoad(t *testing.T) {
	seen := t0.Add(-3 * time.Minute)
	t.Run("UI-9_two_hosts_match_their_golden_file", func(t *testing.T) {
		fleet := fakeFleet{hosts: []wire.Host{
			{Name: hostNUC, Workers: []wire.Worker{{Agent: "ta-r1", Project: projAlpha, Kind: wire.WorkerManaged,
				Status: string(model.RunWorking), TaskID: "ta"}}},
			{Name: hostBox, Warning: warnSlow, LastSeen: &seen},
		}}
		e := newHostEnv(t, fleet, hostPlacement)
		fillHostRuns(t, e)
		got, err := json.MarshalIndent(snapshot(t, e).Hosts, "", "  ")
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		got = append(got, '\n')
		golden := filepath.Join("testdata", "hosts.golden.json")
		if *update {
			if err := os.WriteFile(golden, got, 0o600); err != nil {
				t.Fatalf("write golden: %v", err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("read golden: %v; run go test ./internal/api -update", err)
		}
		if diff := cmp.Diff(string(want), string(got)); diff != "" {
			t.Errorf("hosts (-golden +got):\n%s", diff)
		}
	})
	t.Run("RH-42_the_snapshot_keeps_the_note_of_an_up_host", func(t *testing.T) {
		const note = "other build 1.3.0"
		up := string(model.HostUp)
		e := newHostEnv(t, fakeFleet{hosts: []wire.Host{{Name: hostSpare, State: up, StateNote: note, StateSince: &seen},
			{Name: hostBox, State: up, StateSince: &seen}}}, hostPlacement)
		raw, err := json.Marshal(snapshot(t, e).Hosts)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var got []map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got[0]["state_note"] != note {
			t.Errorf("host = %v, want state_note %q", got[0], note)
		}
		if _, ok := got[1]["state_note"]; ok {
			t.Errorf("host = %v, want no state_note without a note", got[1])
		}
	})
	t.Run("RH-30_the_snapshot_keeps_the_probed_state_and_its_cause", func(t *testing.T) {
		down := string(model.HostTunnelDown)
		e := newHostEnv(t, fakeFleet{hosts: []wire.Host{{Name: hostSpare, State: down, StateCause: warnSlow, StateSince: &seen},
			{Name: hostBox}}}, hostPlacement)
		raw, err := json.Marshal(snapshot(t, e).Hosts)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var got []map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got[0]["state"] != down || got[0]["state_cause"] != warnSlow || got[0]["state_since"] != seen.Format(time.RFC3339Nano) {
			t.Errorf("host = %v, want state, state_cause and state_since", got[0])
		}
		if _, ok := got[1]["state"]; ok {
			t.Errorf("host = %v, want no state for a host nobody probes", got[1])
		}
	})
	t.Run("UI-9_a_host_without_projects_has_capacity_0", func(t *testing.T) {
		e := newHostEnv(t, fakeFleet{hosts: []wire.Host{{Name: hostSpare}}}, hostPlacement)
		fillHostRuns(t, e)
		want := []wire.Host{{Name: hostSpare, Workers: []wire.Worker{}, Projects: []string{}, Reachable: true,
			LastSeen: &t0}}
		if diff := cmp.Diff(want, snapshot(t, e).Hosts); diff != "" {
			t.Errorf("hosts (-want +got):\n%s", diff)
		}
	})
	t.Run("UI-9_a_moved_project_counts_on_its_new_host_and_its_live_run_on_the_old", func(t *testing.T) {
		e := newHostEnv(t, fakeFleet{hosts: []wire.Host{{Name: hostNUC}, {Name: hostBox}}}, hostPlacement)
		fillHostRuns(t, e)
		type load struct {
			Capacity, Used int
			Projects       []string
		}
		got := map[string]load{}
		for _, h := range snapshot(t, e).Hosts {
			got[h.Name] = load{h.Capacity, h.Used, h.Projects}
		}
		want := map[string]load{
			hostNUC: {Capacity: 3, Used: 1, Projects: []string{projGamma}},
			hostBox: {Capacity: 3, Used: 1, Projects: []string{projAlpha, projBeta}},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("load (-want +got):\n%s", diff)
		}
	})
	t.Run("UI-9_an_unreachable_host_keeps_its_load_and_the_time_it_was_last_read", func(t *testing.T) {
		fleet := &flipFleet{hosts: []wire.Host{{Name: hostBox}}}
		e := newHostEnv(t, fleet, hostPlacement)
		fillHostRuns(t, e)
		read := e.clk.Now()
		if got := snapshot(t, e).Hosts; len(got) != 1 || !got[0].Reachable {
			t.Fatalf("first read = %+v, want box reachable", got)
		}
		e.clk.Advance(5 * time.Minute)
		fleet.set([]wire.Host{{Name: hostBox, Warning: warnSlow}})
		want := []wire.Host{{Name: hostBox, Warning: warnSlow, Workers: []wire.Worker{}, Capacity: 3, Used: 1,
			Projects: []string{projAlpha, projBeta}, Reachable: false, LastSeen: &read}}
		if diff := cmp.Diff(want, snapshot(t, e).Hosts); diff != "" {
			t.Errorf("hosts (-want +got):\n%s", diff)
		}
	})
	t.Run("UI-9_a_host_never_read_has_no_last_seen", func(t *testing.T) {
		e := newHostEnv(t, fakeFleet{hosts: []wire.Host{{Name: hostBox, Warning: warnSlow}}}, hostPlacement)
		got := snapshot(t, e).Hosts
		if len(got) != 1 || got[0].Reachable || got[0].LastSeen != nil {
			t.Errorf("hosts = %+v, want box unreachable without last_seen", got)
		}
	})
	t.Run("UI-26_the_local_and_observe_flags_reach_the_snapshot_with_no_slots_on_the_observed_host", func(t *testing.T) {
		fleet := fakeFleet{hosts: []wire.Host{{Name: hostLocal, Label: "nuc-daemon", Local: true}, {Name: hostSpare, Observe: true}}}
		e := newHostEnv(t, fleet, []ProjectPlacement{{Project: projAlpha, Host: hostLocal, MaxParallel: 2}})
		got := snapshot(t, e).Hosts
		if len(got) != 2 || !got[0].Local || got[0].Label != "nuc-daemon" || got[0].Capacity != 2 || got[0].Observe {
			t.Errorf("local = %+v, want local, labelled, 2 slots", got)
		}
		if got[1].Local || !got[1].Observe || got[1].Capacity != 0 || len(got[1].Projects) != 0 {
			t.Errorf("observed = %+v, want observe with no slots and no projects", got[1])
		}
	})
}

// see SCENARIOS LD-22: the snapshot carries the keeper's idle block of a host as it is, and no idle key for the others
// or without a keeper.
func TestLD22SnapshotCarriesTheIdleBlock(t *testing.T) {
	idle := wire.HostIdle{Since: t0, Free: 3, Waiting: 5, Kind: string(model.WaitPredecessor), Task: "t-1",
		Project: projAlpha, Sentence: "Host nuc: 3 of 4 places free for 15 min while 5 tasks wait."}
	for name, keeper := range map[string]func(string) (wire.HostIdle, bool){
		"keeper":    func(host string) (wire.HostIdle, bool) { return idle, host == hostNUC },
		"no keeper": nil,
	} {
		t.Run(name, func(t *testing.T) {
			clk := clock.NewManual(t0)
			st := storetest.Open(t, clk)
			reg := NewRegistry()
			RegisterBuiltins(reg)
			h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clk, Registry: reg, Projects: fixed(configured),
				Fleet: fakeFleet{hosts: []wire.Host{{Name: hostNUC}, {Name: hostBox}}}, Placement: fixed(hostPlacement),
				HostIdle: keeper})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			hosts := snapshot(t, &env{st: st, clk: clk, srv: srv, reg: reg}).Hosts
			if len(hosts) != 2 {
				t.Fatalf("hosts = %d, want 2", len(hosts))
			}
			var want *wire.HostIdle
			if keeper != nil {
				want = &idle
			}
			if d := cmp.Diff(want, hosts[0].Idle); d != "" {
				t.Errorf("nuc idle (-want +got):\n%s", d)
			}
			if hosts[1].Idle != nil {
				t.Errorf("box idle = %+v, want none", hosts[1].Idle)
			}
		})
	}
}
