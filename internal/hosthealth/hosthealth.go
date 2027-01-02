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
	FlagDisk   = "disk"
)

// protocolDisk is the oldest host protocol number whose host-probe takes --disk; an older one refuses it.
const protocolDisk = 2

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
	// Protocol is faninmcp.Protocol of the host's build; a build without one sends none.
	Protocol int `json:"protocol"`
	// Tunnel is TunnelOK or TunnelDown; Error says why it is down.
	Tunnel string `json:"tunnel"`
	Error  string `json:"error,omitempty"`
	// Platform is what the host's own fanin build is: its OS and architecture, and how many cores it has. A host
	// whose fanin is too old to tell has them empty and zero, which no measured label matches.
	OS    string `json:"os"`
	Arch  string `json:"arch"`
	Cores int    `json:"cores"`
	// Disks are the filesystems of the paths the probe was asked about, in the order it was asked for them.
	Disks []Disk `json:"disks,omitempty"`
}

// Platform is what a host's fanin build runs on, with the bytes free on its measured filesystems.
type Platform struct {
	OS    string
	Arch  string
	Cores int
	Disks []Disk
}

// Measured reports whether the host told its own platform; an old build on the host says nothing.
func (p Platform) Measured() bool { return p.OS != "" && p.Arch != "" }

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
	// Disks are the paths on the host whose filesystems the probe measures.
	Disks []string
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
	// Protocol and MinProtocol bound the host protocol numbers fanind serves.
	Protocol, MinProtocol int
	// Record stores a change; a failed one is tried again after the next probe.
	Record func(ctx context.Context, c Change) error
	// Informed is told of every probe after its health is set: the platform the host told, nil when it said nothing
	// usable, and whether the host answered at all. Nil tells nobody.
	Informed func(ctx context.Context, host string, platform *Platform, answered bool)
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

	mu       sync.Mutex
	health   map[string]model.HostHealth
	platform map[string]Platform
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// New returns a monitor whose hosts are all unreachable until Start's first probe answers.
func New(hosts []Host, d Deps) *Monitor {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	m := &Monitor{hosts: hosts, d: d, log: log, onArm: func(string, time.Duration) {}, health: map[string]model.HostHealth{},
		platform: map[string]Platform{}}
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

// Platform is what the host last told of itself; ok is false without a usable answer, and on a nil monitor.
func (m *Monitor) Platform(host string) (Platform, bool) {
	if m == nil {
		return Platform{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.platform[host]
	return p, ok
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
	// last is the protocol number of the last probe's answer, 0 after a failed one.
	last := 0
	for {
		ch := m.d.Clock.After(wait)
		m.onArm(h.Name, wait)
		select {
		case <-ch:
		case <-ctx.Done():
			return
		}
		state, note, answer, cause := m.probe(ctx, h, last, tunnels)
		if ctx.Err() != nil {
			return
		}
		last = answer.Protocol
		platform := m.setPlatform(ctx, h.Name, state, answer)
		m.set(ctx, h.Name, state, note, cause)
		if m.d.Informed != nil {
			m.d.Informed(ctx, h.Name, platform, answer.Version != "")
		}
		recorded = m.record(ctx, h.Name, recorded, state, cause)
		wait = ProbeEvery
	}
}

func (m *Monitor) set(ctx context.Context, host string, state model.HostState, note string, cause error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.health[host].Note != note {
		m.log.InfoContext(ctx, "hosthealth: host note", "host", host, "note", note)
	}
	next := model.HostHealth{State: state, Note: note, Since: m.health[host].Since}
	if cause != nil {
		next.Cause = cause.Error()
	}
	if m.health[host].State != state {
		next.Since = m.d.Clock.Now()
	}
	m.health[host] = next
}

// setPlatform keeps what an answer says of the host's own build and returns it; a version mismatch keeps nothing,
// because that build is not one fanind serves, and an answer without a platform drops the last one.
func (m *Monitor) setPlatform(ctx context.Context, host string, state model.HostState, a Answer) *Platform {
	p := Platform{OS: a.OS, Arch: a.Arch, Cores: a.Cores, Disks: a.Disks}
	if state == model.HostVersionMismatch {
		p = Platform{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !p.Measured() && len(p.Disks) == 0 {
		delete(m.platform, host)
		return nil
	}
	m.platform[host] = p
	return &p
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

// probe asks h once and judges the answer; every state but up has a cause, only up can have a note. last is the
// protocol number of the previous answer; the answer returned is zero when this probe failed.
func (m *Monitor) probe(ctx context.Context, h Host, last int, tunnels Tunnels) (model.HostState, string, Answer, error) {
	url := "http://" + net.JoinHostPort(loopback, strconv.Itoa(h.Port))
	r := sshexec.New(m.d.Runner, sshexec.Config{Name: h.Name, Address: h.Address, ControlPath: h.ControlPath})
	argv := []string{h.FaninPath, Command, "--" + FlagURL, url}
	if last >= protocolDisk {
		for _, d := range h.Disks {
			argv = append(argv, "--"+FlagDisk, d)
		}
	}
	res, err := r.Run(ctx, runtime.Cmd{Argv: argv, Timeout: ProbeTimeout})
	if err != nil {
		return model.HostUnreachable, "", Answer{}, fmt.Errorf("probe host %s: %w; check its ssh access and that %s has the %s command",
			h.Name, err, h.FaninPath, Command)
	}
	var a Answer
	if err := json.Unmarshal(res.Stdout, &a); err != nil {
		return model.HostUnreachable, "", Answer{}, fmt.Errorf("%w: host %s: %w; check that %s is a fanin CLI", ErrAnswer, h.Name, err, h.FaninPath)
	}
	if a.Version == "" || (a.Tunnel != TunnelOK && a.Tunnel != TunnelDown) {
		return model.HostUnreachable, "", Answer{}, fmt.Errorf("%w: host %s: version %q, tunnel %q; install fanind's fanin build at %s",
			ErrAnswer, h.Name, a.Version, a.Tunnel, h.FaninPath)
	}
	if err := m.checkProtocol(h, a.Protocol); err != nil {
		return model.HostVersionMismatch, "", a, err
	}
	if a.Tunnel != TunnelOK {
		return model.HostTunnelDown, "", a, fmt.Errorf("host %s: %s did not answer through the tunnel: %s; check that tunnel_port %d is free there",
			h.Name, url, a.Error, h.Port)
	}
	// Only an ended process counts: this probe is newer than the tunnel's own last one.
	if st, ok := tunnels.State(h.Name); !ok || errors.Is(st.Err, hosttunnel.ErrTunnelEnded) {
		return model.HostTunnelDown, "", a, fmt.Errorf("host %s has no running tunnel: %w", h.Name, errors.Join(hosttunnel.ErrTunnelEnded, st.Err))
	}
	if !sameBuild(a.Version, m.d.Version) {
		return model.HostUp, "other build " + a.Version, a, nil
	}
	return model.HostUp, "", a, nil
}

// checkProtocol refuses a host protocol number outside the served range, and a missing one.
func (m *Monitor) checkProtocol(h Host, protocol int) error {
	if protocol < 1 {
		return fmt.Errorf("host %s: the fanin at fanin_path %s reports no protocol number; install fanind's build there",
			h.Name, h.FaninPath)
	}
	if protocol < m.d.MinProtocol || protocol > m.d.Protocol {
		return fmt.Errorf("host %s: fanin speaks protocol %d, fanind serves %d to %d; install fanind's build at %s",
			h.Name, protocol, m.d.MinProtocol, m.d.Protocol, h.FaninPath)
	}
	return nil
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
