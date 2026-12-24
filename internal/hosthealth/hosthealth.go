// Package hosthealth probes each remote worker host over ssh and keeps its health: up, tunnel_down, unreachable or
// version_mismatch (spec remote-hosts.md, Health; RH-28).
package hosthealth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/hosttunnel"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/version"
)

// Limits of the probe.
const (
	// ProbeFirst is the wait before the first probe, so the tunnel's first probe has a chance to answer.
	ProbeFirst = hosttunnel.ProbeFirst
	// ProbeEvery is the wait between two probes of a host (HostProbeEvery).
	ProbeEvery = 30 * time.Second
	// ProbeTimeout bounds one probe's ssh call.
	ProbeTimeout = 30 * time.Second
)

// The command the probe runs on the host and its tunnel answers.
const (
	Command    = "host-probe"
	FlagURL    = "url"
	TunnelOK   = "ok"
	TunnelDown = "down"
)

// loopback is the host's address the tunnel binds.
const loopback = "127.0.0.1"

// devVersion is the version of a build without a stamp; such a build is told apart by its commit.
const devVersion = "dev"

// The causes of a host that is not up.
var (
	// ErrNotProbed is the cause of a host before its first probe answered.
	ErrNotProbed = errors.New("hosthealth: host not probed yet")
	// ErrAnswer matches a probe answer that could not be read.
	ErrAnswer = errors.New("hosthealth: unreadable probe answer")
)

// Answer is what fanin host-probe prints on the host.
type Answer struct {
	Version string `json:"version"`
	// Tunnel is TunnelOK or TunnelDown; Error says why it is down.
	Tunnel string `json:"tunnel"`
	Error  string `json:"error,omitempty"`
}

// Host is one remote worker host.
type Host struct {
	// Name is the host's name in hosts.yaml, Address its ssh destination.
	Name    string
	Address string
	// FaninPath is the fanin CLI on the host, Port the loopback port of the reverse tunnel there.
	FaninPath string
	Port      int
	// ControlPath is the host's shared ssh socket, empty without control_master (RH-3).
	ControlPath string
}

// Change is one state change of a host.
type Change struct {
	Host     string
	From, To model.HostState
	Cause    string
}

// Deps are the monitor's seams.
type Deps struct {
	// Runner runs the local ssh of each probe.
	Runner runtime.Runner
	Clock  clock.Clock
	// Version is fanind's own build, as BuildVersion gives it.
	Version string
	// Record stores a change; a failed one is tried again after the next probe.
	Record func(ctx context.Context, c Change) error
	// Log is nil for slog.Default.
	Log *slog.Logger
}

// Tunnels reads the state of a host's tunnel process; *hosttunnel.Supervisor is the real one.
type Tunnels interface {
	State(host string) (hosttunnel.Status, bool)
}

// Monitor probes every host and keeps the newest health of each.
type Monitor struct {
	hosts []Host
	d     Deps
	log   *slog.Logger
	// onArm is told of every clock wait once it is armed; tests use it to step the manual clock.
	onArm func(host string, d time.Duration)

	mu     sync.Mutex
	health map[string]model.HostHealth
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns a monitor whose hosts are all unreachable until Start's first probe answers.
func New(hosts []Host, d Deps) *Monitor {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	m := &Monitor{hosts: hosts, d: d, log: log, onArm: func(string, time.Duration) {}, health: map[string]model.HostHealth{}}
	for _, h := range hosts {
		m.health[h.Name] = model.HostHealth{State: model.HostUnreachable, Cause: ErrNotProbed.Error(), Since: d.Clock.Now()}
	}
	return m
}

// Health is host's newest health; ok is false for a host the monitor does not probe, and on a nil monitor.
func (m *Monitor) Health(host string) (model.HostHealth, bool) {
	if m == nil {
		return model.HostHealth{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.health[host]
	return h, ok
}

// Start probes every host until Stop; ctx's values reach the goroutines, its end does not stop them.
func (m *Monitor) Start(ctx context.Context, tunnels Tunnels) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()
	for _, h := range m.hosts {
		m.wg.Add(1)
		safego.Go(ctx, m.log, func(ctx context.Context) {
			defer m.wg.Done()
			m.run(ctx, h, tunnels)
		})
	}
}

// Stop ends the probes and waits for them; a second call returns at once.
func (m *Monitor) Stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
}

func (m *Monitor) run(ctx context.Context, h Host, tunnels Tunnels) {
	recorded, wait := model.HostUnreachable, ProbeFirst
	for {
		ch := m.d.Clock.After(wait)
		m.onArm(h.Name, wait)
		select {
		case <-ch:
		case <-ctx.Done():
			return
		}
		state, cause := m.probe(ctx, h, tunnels)
		if ctx.Err() != nil {
			return
		}
		m.set(h.Name, state, cause)
		recorded = m.record(ctx, h.Name, recorded, state, cause)
		wait = ProbeEvery
	}
}

func (m *Monitor) set(host string, state model.HostState, cause error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := model.HostHealth{State: state, Since: m.health[host].Since}
	if cause != nil {
		next.Cause = cause.Error()
	}
	if m.health[host].State != state {
		next.Since = m.d.Clock.Now()
	}
	m.health[host] = next
}

// record stores the change from the state recorded last and returns the state that is recorded now.
func (m *Monitor) record(ctx context.Context, host string, from, to model.HostState, cause error) model.HostState {
	if from == to {
		return from
	}
	c := Change{Host: host, From: from, To: to}
	if cause != nil {
		c.Cause = cause.Error()
	}
	m.log.InfoContext(ctx, "hosthealth: host state", "host", host, "from", from, "state", to, "err", cause)
	if err := m.d.Record(ctx, c); err != nil {
		m.log.ErrorContext(ctx, "hosthealth: host state not recorded, tried again after the next probe", "host", host, "err", err)
		return from
	}
	return to
}

// probe asks h once and judges the answer; every state but up has a cause.
func (m *Monitor) probe(ctx context.Context, h Host, tunnels Tunnels) (model.HostState, error) {
	url := "http://" + net.JoinHostPort(loopback, strconv.Itoa(h.Port))
	r := sshexec.New(m.d.Runner, sshexec.Config{Name: h.Name, Address: h.Address, ControlPath: h.ControlPath})
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{h.FaninPath, Command, "--" + FlagURL, url}, Timeout: ProbeTimeout})
	if err != nil {
		return model.HostUnreachable, fmt.Errorf("probe host %s: %w; check its ssh access and that %s has the %s command",
			h.Name, err, h.FaninPath, Command)
	}
	var a Answer
	if err := json.Unmarshal(res.Stdout, &a); err != nil {
		return model.HostUnreachable, fmt.Errorf("%w: host %s: %w; check that %s is a fanin CLI", ErrAnswer, h.Name, err, h.FaninPath)
	}
	if a.Version == "" || (a.Tunnel != TunnelOK && a.Tunnel != TunnelDown) {
		return model.HostUnreachable, fmt.Errorf("%w: host %s: version %q, tunnel %q; install fanind's fanin build at %s",
			ErrAnswer, h.Name, a.Version, a.Tunnel, h.FaninPath)
	}
	if !sameBuild(a.Version, m.d.Version) {
		return model.HostVersionMismatch, fmt.Errorf("host %s has fanin %s, fanind is %s; install fanind's build at %s",
			h.Name, a.Version, m.d.Version, h.FaninPath)
	}
	if a.Tunnel != TunnelOK {
		return model.HostTunnelDown, fmt.Errorf("host %s: %s did not answer through the tunnel: %s; check that tunnel_port %d is free there",
			h.Name, url, a.Error, h.Port)
	}
	// Only an ended process counts: this probe is newer than the tunnel's own last one.
	if st, ok := tunnels.State(h.Name); !ok || errors.Is(st.Err, hosttunnel.ErrTunnelEnded) {
		return model.HostTunnelDown, fmt.Errorf("host %s has no running tunnel: %w", h.Name, errors.Join(hosttunnel.ErrTunnelEnded, st.Err))
	}
	return model.HostUp, nil
}

// BuildVersion is this binary's version as the probe compares it: the stamp, or dev+<commit> without one.
func BuildVersion() string { return buildVersion(version.Version, version.CommitID()) }

func buildVersion(v, commit string) string {
	if v != devVersion || commit == version.CommitUnknown {
		return v
	}
	return devVersion + "+" + commit
}

// sameBuild reports whether both sides run one build; a dev build without a commit matches nothing.
func sameBuild(host, daemon string) bool { return host == daemon && host != devVersion }
