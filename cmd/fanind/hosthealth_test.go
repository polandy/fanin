package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// clonesDir is the parent of the fixture checkouts.
const clonesDir = "/srv/clones"

func TestRH28EveryTunnelHostIsProbed(t *testing.T) {
	cfg := config.Config{
		Hosts: map[string]config.Host{
			"w1": {Name: "w1", Address: pushAddr, FaninPath: remoteFanin, Workdir: "/srv/workdir", TunnelPort: 7421},
			"w2": {Name: "w2", Address: "orch.example.org", Observe: true},
		},
		Projects: []config.Project{
			{Name: "a", Loop: config.LoopFanin, Host: "w1", Path: "/srv/clones/a"},
			{Name: "b", Loop: config.LoopFanin, Host: "w1", Path: "/srv/elsewhere/b", WorktreeDir: "/srv/trees"},
			{Name: "c", Loop: config.LoopFanin, Host: "w1", Path: "/srv/clones/c"},
			{Name: "d", Loop: config.LoopBash, Host: "w1", Path: "/srv/bash/d"},
		},
	}
	want := []hosthealth.Host{{Name: "w1", Address: pushAddr, FaninPath: remoteFanin, Port: 7421,
		Disks: []string{clonesDir, "/srv/trees", "/srv/workdir"}}}
	if d := cmp.Diff(want, healthHosts(cfg)); d != "" {
		t.Fatalf("probed hosts (-want +got):\n%s", d)
	}
	clk := clock.NewManual(time.Unix(0, 0))
	hd := healthDeps(storetest.Open(t, clk), slog.New(slog.DiscardHandler), deps{clock: clk})
	if hd.Protocol != faninmcp.Protocol || hd.MinProtocol != faninmcp.MinProtocol || hd.Version != hosthealth.BuildVersion() {
		t.Errorf("monitor deps = protocol %d, min %d, version %q, want faninmcp's bounds and this build",
			hd.Protocol, hd.MinProtocol, hd.Version)
	}
	m := newHostHealth(cfg, storetest.Open(t, clk), slog.New(slog.DiscardHandler), deps{clock: clk})
	if h, ok := m.Health("w1"); !ok || h.State != model.HostUnreachable {
		t.Errorf("health of w1 = %+v, %v, want unreachable before the first probe", h, ok)
	}
	if _, ok := m.Health("w2"); ok {
		t.Error("an observed host is probed")
	}
}

func TestRH28ChangeAppendsOneHostStateEvent(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, clock.NewManual(time.Unix(0, 0)))
	c := hosthealth.Change{Host: "w1", From: model.HostUp, To: model.HostTunnelDown, Cause: "refused"}
	if err := recordHostState(st)(ctx, c); err != nil {
		t.Fatalf("record: %v", err)
	}
	evs, err := st.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Type != model.EventHostState || evs[0].Detail != "w1: up -> tunnel_down: refused" {
		t.Fatalf("events = %+v, want one host_state", evs)
	}
	want := model.Attrs{model.AttrHost: "w1", model.AttrHostWas: "up", model.AttrHostState: "tunnel_down"}
	if d := cmp.Diff(want, evs[0].Attrs); d != "" {
		t.Errorf("attrs (-want +got):\n%s", d)
	}
	c.To = "gone"
	if err := recordHostState(st)(ctx, c); err == nil {
		t.Error("an unknown state was recorded")
	}
}

func TestLD5EveryListedHostIsAskedForItsProjectsDisks(t *testing.T) {
	cfg := config.Config{
		Hosts: map[string]config.Host{
			"a": {Name: "a", Address: "a.example.org", Workdir: "/srv/work-a", TunnelPort: 7421},
			"b": {Name: "b", Address: "b.example.org", Workdir: "/srv/work-b", TunnelPort: 7422},
		},
		Projects: []config.Project{
			{Name: "p", Loop: config.LoopFanin, Host: "a", Hosts: []string{"a", "b"}, Path: "/srv/clones/p"},
		},
	}
	got := map[string][]string{}
	for _, h := range healthHosts(cfg) {
		got[h.Name] = h.Disks
	}
	want := map[string][]string{"a": {clonesDir, "/srv/work-a"}, "b": {clonesDir, "/srv/work-b"}}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("disks (-want +got):\n%s", d)
	}
}
