package main

import (
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
)

const (
	pushAddr    = "fanin@example.org"
	pushUnknown = "nope"
)

// see SCENARIOS RH-23
func TestRH23PushHostsAreTheSSHHostsOfHostsYAML(t *testing.T) {
	cfg := config.Config{Hosts: map[string]config.Host{
		hostBox:          {Name: hostBox, Address: pushAddr},
		config.HostLocal: {Name: config.HostLocal, Local: true},
	}}
	remote := testutil.NewRecordingRunner(t)
	hosts := pushHosts(cfg, remote)
	h, err := hosts(hostBox)
	if err != nil {
		t.Fatalf("host box: %v", err)
	}
	if h.Name != hostBox || h.Address != pushAddr || h.SSHCommand != "ssh -o BatchMode=yes -o ConnectTimeout=15" || h.Runner == nil {
		t.Errorf("host = %+v, want box at %s with the ssh runner's command", h, pushAddr)
	}
	for _, name := range []string{"gone", config.HostLocal} {
		if _, err := hosts(name); !errors.Is(err, errNoPushHost) {
			t.Errorf("host %q: err = %v, want errNoPushHost", name, err)
		}
	}
	if calls := remote.Calls(); len(calls) != 0 {
		t.Errorf("resolving hosts ran %q, want nothing", calls)
	}
}

// see SCENARIOS RH-25
func TestRH25PushDeliveryUsesTheProjectsForge(t *testing.T) {
	f, cfg, _, err := forgeSeam(t, faninConfig(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := pushDelivery(cfg, nil, f)
	var _ sched.Deliverer = d
	p := betaOf(t, cfg)
	if _, err := d.Forge(t.Context(), p); err != nil {
		t.Errorf("forge of %s: %v", p.Name, err)
	}
	if _, err := d.Forge(t.Context(), config.Project{Name: pushUnknown}); err == nil {
		t.Error("forge of an unknown project: want an error")
	}
	want := forge.PRURL(forge.Kind(cfg.Forges[p.Forge].Kind), cfg.Forges[p.Forge].URL, ghRepo, ghPRNumber)
	if got := d.PRURL(p, ghRepo, ghPRNumber); got != want || got == "" {
		t.Errorf("PRURL = %q, want %q", got, want)
	}
	if got := d.Mirror(p); got != "" {
		t.Errorf("Mirror without a mirror directory = %q, want empty", got)
	}
}

// see SCENARIOS RH-37
func TestRH37PushWithoutForgesFailsClosed(t *testing.T) {
	if d := pushDeliverer(config.Config{}, nil, nil); d != (sched.NoDeliverer{}) {
		t.Errorf("deliverer without forges = %T, want sched.NoDeliverer", d)
	}
	f, cfg, _, err := forgeSeam(t, faninConfig(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pushDeliverer(cfg, nil, f).(sched.BranchDelivery); !ok {
		t.Error("deliverer with forges: want sched.BranchDelivery")
	}
}
