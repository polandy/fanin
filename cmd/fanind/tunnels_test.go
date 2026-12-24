package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosttunnel"
)

const remoteFanin = "/bin/fanin"

// see SCENARIOS RH-13
func TestRH13TunnelHostsOnePerWorkerHost(t *testing.T) {
	cfg := config.Config{
		Hosts: map[string]config.Host{
			"w1": {Name: "w1", Address: "fanin@example.org", FaninPath: remoteFanin, Workdir: "/w", TunnelPort: 7421},
			"w2": {Name: "w2", Address: "w2.example.org", FaninPath: remoteFanin, Workdir: "/w", TunnelPort: 7422},
			"w3": {Name: "w3", Address: "w3.example.org"},
			"w4": {Name: "w4", Address: "w4.example.org", FaninPath: remoteFanin, Workdir: "/w", TunnelPort: 7423},
		},
		Projects: []config.Project{
			{Name: "a", Loop: config.LoopFanin, Host: "w1"},
			{Name: "b", Loop: config.LoopFanin, Host: "w1"},
			{Name: "c", Loop: config.LoopFanin, Host: "w2"},
			{Name: "d", Loop: config.LoopBash, Host: "w3"},
			{Name: "e", Loop: config.LoopBash, Host: "w4"},
			{Name: "f", Loop: config.LoopFanin, Host: config.HostLocal},
		},
	}
	want := []hosttunnel.Host{{Name: "w1", Address: "fanin@example.org", Port: 7421}, {Name: "w2", Address: "w2.example.org", Port: 7422}}
	if d := cmp.Diff(want, tunnelHosts(cfg)); d != "" {
		t.Fatalf("tunnel hosts (-want +got):\n%s", d)
	}
}

// see SCENARIOS RH-13
func TestRH13StartTunnelsWithoutWorkerHostsStops(t *testing.T) {
	d := deps{clock: clock.NewManual(time.Unix(0, 0))}
	s := startTunnels(context.Background(), config.Config{}, "127.0.0.1:7420", slog.New(slog.DiscardHandler), d)
	s.Stop()
	if _, ok := s.State("w1"); ok {
		t.Fatal("a tunnel without a worker host")
	}
}

// see SCENARIOS RH-3
func TestControlPathFollowsTheHostKeyRH3(t *testing.T) {
	cfg := config.Config{
		Store: "/srv/fanin/fanin.db",
		Hosts: map[string]config.Host{
			"w1": {Name: "w1", Address: "a.example.org", TunnelPort: 7421, ControlMaster: true},
			"w2": {Name: "w2", Address: "b.example.org", TunnelPort: 7422},
		},
		Projects: []config.Project{{Name: "a", Loop: config.LoopFanin, Host: "w1"}, {Name: "b", Loop: config.LoopFanin, Host: "w2"}},
	}
	sock := "/srv/fanin/state/ssh/w1.sock"
	got := tunnelHosts(cfg)
	if len(got) != 2 || got[0].ControlPath != sock || got[1].ControlPath != "" {
		t.Errorf("tunnel hosts = %+v, want %s for w1 only", got, sock)
	}
	if got := healthHosts(cfg); len(got) != 2 || got[0].ControlPath != sock || got[1].ControlPath != "" {
		t.Errorf("health hosts = %+v, want %s for w1 only", got, sock)
	}
	for name, want := range map[string]string{"w1": sock, "w2": ""} {
		if got := controlPath(cfg, cfg.Hosts[name]); got != want {
			t.Errorf("controlPath(%s) = %q, want %q", name, got, want)
		}
	}
}

// see SCENARIOS RH-29: every listed worker host gets a tunnel, which fanin doctor probes through.
func TestRH29TunnelHostsCoverEveryListedHost(t *testing.T) {
	cfg := config.Config{
		Hosts: map[string]config.Host{
			"w1": {Name: "w1", Address: "w1.example.org", TunnelPort: 7421},
			"w2": {Name: "w2", Address: "w2.example.org", TunnelPort: 7422},
		},
		Projects: []config.Project{{Name: "a", Loop: config.LoopFanin, Host: config.HostLocal,
			Hosts: []string{config.HostLocal, "w2", "w1"}}},
	}
	want := []hosttunnel.Host{{Name: "w1", Address: "w1.example.org", Port: 7421}, {Name: "w2", Address: "w2.example.org", Port: 7422}}
	if d := cmp.Diff(want, tunnelHosts(cfg)); d != "" {
		t.Fatalf("tunnel hosts (-want +got):\n%s", d)
	}
}
