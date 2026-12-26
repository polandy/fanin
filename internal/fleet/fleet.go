// Package fleet builds the hosts view of the snapshot: the daemon's own host, then every host of hosts.yaml, each
// with the agents hc lists there (SCENARIOS UI-24, UI-25).
package fleet

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/safego"
)

// HostTimeout bounds one host's read; CacheTTL is how long a host's answer, or its failure, is reused.
const (
	HostTimeout = 5 * time.Second
	CacheTTL    = 10 * time.Second
)

const hcProgram = "hc"

// Managed is an unfinished run's agent: hc terminals with its host and name are managed workers.
type Managed struct {
	Host    string
	Agent   string
	Project string
	TaskID  string
}

// Deps is what New needs; Hostname defaults to os.Hostname.
type Deps struct {
	// Config is read on every call, so a reload shows at once.
	Config config.Source
	Runner runtime.Runner
	Clock  clock.Clock
	// Managed lists the agents of the unfinished runs; an error leaves every terminal an owner session.
	Managed func(ctx context.Context) ([]Managed, error)
	// Health is the probed health of a remote worker host; ok is false for one nobody probes, nil probes none (RH-30).
	Health   func(host string) (h model.HostHealth, ok bool)
	Hostname func() (string, error)
	Log      *slog.Logger
}

// Fleet implements api.Fleet over hc.
type Fleet struct {
	deps  Deps
	mu    sync.Mutex
	cache map[string]entry
}

type entry struct {
	at   time.Time
	read reading
}

// reading is what one host answered: its terminals, or why not.
type reading struct {
	terminals []terminal
	err       error
}

// terminal is one entry of hc ls --json.
type terminal struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Status  string `json:"status"`
}

// New returns the fleet of d.
func New(d Deps) *Fleet {
	if d.Hostname == nil {
		d.Hostname = os.Hostname
	}
	return &Fleet{deps: d, cache: map[string]entry{}}
}

// Hosts lists local first, then the hosts of hosts.yaml by name. A host that cannot be read carries its error as
// Warning; Hosts itself never fails.
func (f *Fleet) Hosts(ctx context.Context) ([]wire.Host, error) {
	cfg := f.deps.Config.Current()
	names := append([]string{config.HostLocal}, slices.Sorted(maps.Keys(cfg.Hosts))...)
	reads := make([]reading, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		safego.Go(ctx, f.deps.Log, func(ctx context.Context) {
			defer wg.Done()
			reads[i] = f.read(ctx, name)
		})
	}
	wg.Wait()
	managed := f.managed(ctx)
	label, err := f.deps.Hostname()
	if err != nil {
		f.deps.Log.WarnContext(ctx, "fleet: hostname not read", "error", err)
		label = ""
	}
	out := make([]wire.Host, len(names))
	for i, name := range names {
		h := wire.Host{Name: name, Workers: []wire.Worker{}}
		if name == config.HostLocal {
			h.Local, h.Label = true, label
		} else {
			h.Observe = cfg.Hosts[name].Observe
		}
		if reads[i].err != nil {
			h.Warning = reads[i].err.Error()
		} else {
			h.Workers = workers(reads[i].terminals, name, managed)
		}
		if !h.Local {
			f.addHealth(&h, managed)
		}
		out[i] = h
	}
	return out, nil
}

// addHealth sets h's probed state, kept apart from Warning: hc and the probe reach the host on their own. A host that
// is not up lists its live runs with status unknown, whatever hc answered (RH-31).
func (f *Fleet) addHealth(h *wire.Host, managed map[[2]string]Managed) {
	if f.deps.Health == nil {
		return
	}
	health, ok := f.deps.Health(h.Name)
	if !ok {
		return
	}
	h.State, h.StateCause, h.StateSince = string(health.State), health.Cause, &health.Since
	h.StateNote = health.Note
	if health.Up() {
		return
	}
	h.Workers = []wire.Worker{}
	for _, m := range managed {
		if m.Host == h.Name {
			h.Workers = append(h.Workers, wire.Worker{Agent: m.Agent, Project: m.Project, TaskID: m.TaskID,
				Status: wire.WorkerUnknown, Kind: wire.WorkerManaged})
		}
	}
	slices.SortFunc(h.Workers, func(a, b wire.Worker) int { return cmp.Compare(a.Agent, b.Agent) })
}

// managed indexes the unfinished runs' agents by host and name.
func (f *Fleet) managed(ctx context.Context) map[[2]string]Managed {
	out := map[[2]string]Managed{}
	if f.deps.Managed == nil {
		return out
	}
	ms, err := f.deps.Managed(ctx)
	if err != nil {
		f.deps.Log.WarnContext(ctx, "fleet: runs not read; every agent shows as an owner session", "error", err)
		return out
	}
	for _, m := range ms {
		out[[2]string{m.Host, m.Agent}] = m
	}
	return out
}

// workers keeps the agents among the terminals: those with a status; a plain shell has none.
func workers(ts []terminal, host string, managed map[[2]string]Managed) []wire.Worker {
	out := []wire.Worker{}
	for _, t := range ts {
		if t.State != "live" || t.Status == "" {
			continue
		}
		w := wire.Worker{Agent: t.Name, Session: t.Address, Status: t.Status, Kind: wire.WorkerOwner,
			WaitingOwner: t.Status == hc.StatusBlocked}
		if w.Agent == "" {
			w.Agent = t.Address
		}
		if m, ok := managed[[2]string{host, t.Name}]; ok && t.Name != "" {
			w.Kind, w.Project, w.TaskID = wire.WorkerManaged, m.Project, m.TaskID
		}
		out = append(out, w)
	}
	return out
}

// read answers from the cache inside the TTL, else asks the host through hc.
func (f *Fleet) read(ctx context.Context, host string) reading {
	now := f.deps.Clock.Now()
	f.mu.Lock()
	e, ok := f.cache[host]
	f.mu.Unlock()
	if ok && now.Sub(e.at) < CacheTTL {
		return e.read
	}
	r := f.ask(ctx, host)
	f.mu.Lock()
	f.cache[host] = entry{at: now, read: r}
	f.mu.Unlock()
	return r
}

// ask runs hc ls on host: locally, or through hc exec --on for a remote one.
func (f *Fleet) ask(ctx context.Context, host string) reading {
	argv := []string{hcProgram}
	if host != config.HostLocal {
		argv = append(argv, "exec", "--on", host, hcProgram)
	}
	argv = append(argv, "ls", "--json")
	res, err := f.deps.Runner.Run(ctx, runtime.Cmd{Argv: argv, Timeout: HostTimeout})
	if err != nil {
		return reading{err: fmt.Errorf("host %s not read: %w; check hc machine ls and the host's ssh", host, err)}
	}
	var ls struct {
		Terminals []terminal `json:"terminals"`
	}
	if err := json.Unmarshal(res.Stdout, &ls); err != nil {
		return reading{err: fmt.Errorf("host %s: %s answered no terminal list: %w; check hc ls --json there", host, strings.Join(argv, " "), err)}
	}
	return reading{terminals: ls.Terminals}
}
