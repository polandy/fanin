package main

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/mirror"
)

// hostCores is sched.Deps.HostCores: this host's cores when it is the control host, else the cores its own fanin
// last told; false when nobody measured them.
func hostCores(platform func(host string) (hosthealth.Platform, bool), local int) func(host string) (int, bool) {
	return func(host string) (int, bool) {
		if host == config.HostLocal {
			return local, local > 0
		}
		p, ok := platform(host)
		if !ok || p.Cores < 1 {
			return 0, false
		}
		return p.Cores, true
	}
}

// hostPlatform is sched.Deps.HostPlatform: the OS and architecture the host's own fanin build runs on, empty until it
// first tells.
func hostPlatform(platform func(host string) (hosthealth.Platform, bool),
	localOS, localArch string) func(host string) (string, string) {
	return func(host string) (string, string) {
		if host == config.HostLocal {
			return localOS, localArch
		}
		p, ok := platform(host)
		if !ok {
			return "", ""
		}
		return p.OS, p.Arch
	}
}

// hostMirror is sched.Deps.HostMirror: the mirror under state that feeds a worker host must exist before a new task
// goes there. A mirror found once is not looked for again; the feed names one that vanished.
func hostMirror(live config.Source, state string) func(p config.Project, host string) error {
	var mu sync.Mutex
	found := map[string]bool{}
	return func(p config.Project, host string) error {
		if host == config.HostLocal {
			return nil
		}
		h := live.Current().Hosts[host]
		h.Name = host
		dir := mirror.Path(state, h, p.Name)
		mu.Lock()
		defer mu.Unlock()
		if found[dir] {
			return nil
		}
		switch _, err := os.Stat(dir); {
		case err == nil:
			found[dir] = true
			return nil
		case errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("%w: project %s has no mirror at %s; run `git clone --bare <origin url> %s` once",
				mirror.ErrNoMirror, p.Name, dir, dir)
		default:
			return fmt.Errorf("mirror of project %s not read: %w; fix its permissions", p.Name, err)
		}
	}
}
