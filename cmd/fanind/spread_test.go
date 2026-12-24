package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/mirror"
)

// hostBare is a host whose reading has no cores.
const hostBare = "bare"

// TestHostCores covers SCENARIOS LD-13: the cores of a worker host come from its newest reading, this host's are its
// own, and a host without a usable reading has none.
func TestHostCores(t *testing.T) {
	four, zero := 4, 0
	readings := map[string]hostload.Reading{hostBox: {Cores: &four}, hostNUC: {Cores: &zero}, hostBare: {}}
	cores := hostCores(func(h string) (hostload.Reading, bool) { r, ok := readings[h]; return r, ok }, 8)
	for _, tc := range []struct {
		host string
		want int
		ok   bool
	}{
		{config.HostLocal, 8, true}, {hostBox, 4, true}, {hostNUC, 0, false}, {hostBare, 0, false}, {"unread", 0, false},
	} {
		if got, ok := cores(tc.host); got != tc.want || ok != tc.ok {
			t.Errorf("LD-13 cores of %s = %d, %v; want %d, %v", tc.host, got, ok, tc.want, tc.ok)
		}
	}
	if got, ok := hostCores(func(string) (hostload.Reading, bool) { return hostload.Reading{}, false }, 0)(config.HostLocal); ok {
		t.Errorf("LD-13 cores of this host when unknown = %d, true; want none", got)
	}
}

// TestHostMirror covers SCENARIOS LD-17: a worker host needs the project's mirror on the control host; one that is
// missing or cannot be read is named with what to do.
func TestHostMirror(t *testing.T) {
	state := t.TempDir()
	cfg := config.Config{Hosts: map[string]config.Host{hostBox: {Name: hostBox}, hostNUC: {Name: hostNUC, MirrorDir: "blocked"}}}
	p := config.Project{Name: project}
	check := hostMirror(config.NewLive(cfg), state)
	if err := check(p, config.HostLocal); err != nil {
		t.Errorf("LD-17 this host = %v, want no mirror needed", err)
	}
	dir := mirror.Path(state, cfg.Hosts[hostBox], p.Name)
	err := check(p, hostBox)
	if !errors.Is(err, mirror.ErrNoMirror) || !strings.Contains(err.Error(), "git clone --bare") || !strings.Contains(err.Error(), dir) {
		t.Errorf("LD-17 missing mirror = %v, want ErrNoMirror with the clone command for %s", err, dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := check(p, hostBox); err != nil {
		t.Errorf("LD-17 present mirror = %v, want nil", err)
	}
	if err := os.WriteFile(filepath.Join(state, "blocked"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := check(p, hostNUC); err == nil || errors.Is(err, mirror.ErrNoMirror) || !strings.Contains(err.Error(), "not read") {
		t.Errorf("LD-17 unreadable mirror = %v, want an error that is no verdict", err)
	}
}
