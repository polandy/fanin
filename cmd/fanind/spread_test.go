package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/mirror"
)

// hostBare is a host whose platform was never told.
const hostBare = "bare"

// The platforms the hosts tell.
const (
	osLinux   = "linux"
	osDarwin  = "darwin"
	archARM64 = "arm64"
)

// TestHostCores covers SCENARIOS LD-13: the cores of a worker host come from what its fanin last told, this host's
// are its own, and a host that never told has none.
func TestHostCores(t *testing.T) {
	platforms := map[string]hosthealth.Platform{hostBox: {OS: osLinux, Arch: "amd64", Cores: 4}, hostNUC: {OS: osLinux, Arch: "amd64", Cores: 0}, hostBare: {}}
	cores := hostCores(func(h string) (hosthealth.Platform, bool) { p, ok := platforms[h]; return p, ok }, 8)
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
	if got, ok := hostCores(func(string) (hosthealth.Platform, bool) { return hosthealth.Platform{}, false }, 0)(config.HostLocal); ok {
		t.Errorf("LD-13 cores of this host when unknown = %d, true; want none", got)
	}
}

// TestHostPlatform covers SCENARIOS LD-15: this host answers its own build's OS and architecture, a worker host the
// ones its fanin told, and empty until it first told.
func TestHostPlatform(t *testing.T) {
	platforms := map[string]hosthealth.Platform{hostBox: {OS: osLinux, Arch: archARM64, Cores: 4}}
	platform := hostPlatform(func(h string) (hosthealth.Platform, bool) { p, ok := platforms[h]; return p, ok }, osDarwin, archARM64)
	for _, tc := range []struct {
		host, os, arch string
	}{
		{config.HostLocal, osDarwin, archARM64}, {hostBox, osLinux, archARM64}, {"unread", "", ""},
	} {
		if os, arch := platform(tc.host); os != tc.os || arch != tc.arch {
			t.Errorf("LD-15 platform of %s = %q/%q, want %q/%q", tc.host, os, arch, tc.os, tc.arch)
		}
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
