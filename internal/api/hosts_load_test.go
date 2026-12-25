package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/storetest"
)

// loadsOf is a keeper that answers blocks by host, and none for a host it has not got.
func loadsOf(blocks map[string]wire.HostLoad) func(string) (wire.HostLoad, bool) {
	return func(host string) (wire.HostLoad, bool) {
		b, ok := blocks[host]
		return b, ok
	}
}

func newLoadEnv(t *testing.T, loads func(string) (wire.HostLoad, bool)) *env {
	t.Helper()
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clk, Registry: reg, Projects: fixed(configured),
		Fleet: fakeFleet{hosts: []wire.Host{{Name: hostNUC}, {Name: hostBox}}}, Placement: fixed(hostPlacement),
		HostLoads: loads})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{st: st, clk: clk, srv: srv, reg: reg}
}

// see SCENARIOS UI-38: the snapshot carries the keeper's block of each host as it is, and judges nothing itself.
func TestUI38SnapshotCarriesTheKeepersBlock(t *testing.T) {
	full := wire.HostLoad{State: string(model.HostLoadFull), Mode: "observe", Measure: "load", Sentence: "Full: load 3.1 per core, limit 1.0",
		LoadPerCore: &wire.LoadNumber{Value: 3.1, Limit: 1}, Workers: wire.LoadNumber{Value: 6, Limit: 6}, HeldTasks: []string{"t1"}}
	e := newLoadEnv(t, loadsOf(map[string]wire.HostLoad{hostNUC: full}))
	hosts := snapshot(t, e).Hosts
	if len(hosts) != 2 {
		t.Fatalf("hosts = %d, want 2", len(hosts))
	}
	if d := cmp.Diff(&full, hosts[0].Load); d != "" {
		t.Errorf("nuc load (-want +got):\n%s", d)
	}
	if hosts[1].Load != nil {
		t.Errorf("box load = %+v, want none: the keeper has no block for it", hosts[1].Load)
	}
}

// see SCENARIOS UI-40: without a keeper no host has a load key at all.
func TestUI40OffHasNoLoadKey(t *testing.T) {
	e := newLoadEnv(t, nil)
	raw, err := json.Marshal(snapshot(t, e).Hosts)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, h := range got {
		if _, ok := h["load"]; ok {
			t.Errorf("host %v has a load key while off", h["name"])
		}
	}
}
