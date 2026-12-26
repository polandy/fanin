// Package hosttunnel keeps one supervised ssh reverse tunnel per remote worker host, so the host's fanin CLI
// reaches fanind on the host's loopback (spec remote-hosts.md, Reverse tunnel; RH-13 to RH-15).
package hosttunnel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/safego"
)

// Limits of the tunnel and its probe.
const (
	// BackoffMin is the first wait before a tunnel that ended is started again.
	BackoffMin = 5 * time.Second
	// BackoffMax caps the doubling wait; a tunnel that stayed up this long starts the next backoff at BackoffMin.
	BackoffMax = 5 * time.Minute
	// ProbeFirst is the wait from a tunnel's start to its first probe.
	ProbeFirst = 5 * time.Second
	// ProbeEvery is the wait between two probes of a running tunnel (HostProbeEvery).
	ProbeEvery = 30 * time.Second
	// ProbeTimeout bounds one probe's ssh call.
	ProbeTimeout = 30 * time.Second
	// probeCurlSeconds bounds the curl of the health route on the host.
	probeCurlSeconds = "10"
	// serverAliveInterval and serverAliveCountMax let ssh notice a dead connection within 45 s.
	serverAliveInterval = "15"
	serverAliveCountMax = "3"
	// loopback is the only address the tunnel binds on the host.
	loopback = "127.0.0.1"
	// healthPath is fanind's unauthenticated health route the probe asks through the tunnel.
	healthPath = "/api/v1/health"
)

// The kinds of clock waits a tunnel arms.
const (
	armBackoff = "backoff"
	armProbe   = "probe"
)

// State is a tunnel's state as State reports it.
type State string

// The tunnel states.
const (
	// StateUp is a running tunnel whose last probe answered.
	StateUp State = "up"
	// StateDown is a tunnel in its backoff, not yet probed, or whose last probe failed.
	StateDown State = "down"
)

var (
	// ErrTunnelEnded matches a tunnel whose ssh process ended or could not start.
	ErrTunnelEnded = errors.New("hosttunnel: tunnel ended")
	// ErrProbe matches a running tunnel whose health probe did not answer.
	ErrProbe = errors.New("hosttunnel: tunnel probe failed")
	// ErrNotProbed is the cause of a tunnel that has not answered a probe yet.
	ErrNotProbed = errors.New("hosttunnel: tunnel not probed yet")
)

// Host is one remote worker host the supervisor keeps a tunnel to.
type Host struct {
	// Name is the host's name in hosts.yaml.
	Name string
	// Address is the ssh destination.
	Address string
	// Port is the host's tunnel_port, bound on its loopback.
	Port int
	// ControlPath is the probe's shared ssh socket, empty without control_master; the tunnel keeps its own.
	ControlPath string
}

// Status is a tunnel's state, its cause when down and when it last changed.
type Status struct {
	State State
	Err   error
	Since time.Time
}

// Deps are the supervisor's seams.
type Deps struct {
	// Streamer runs the long-lived ssh process of each tunnel.
	Streamer runtime.Streamer
	// Runner runs the local ssh of each probe.
	Runner runtime.Runner
	Clock  clock.Clock
	// Log is nil for slog.Default.
	Log *slog.Logger
}

// Supervisor runs one tunnel per host and restarts each with a capped backoff.
type Supervisor struct {
	listen string
	hosts  []Host
	d      Deps
	log    *slog.Logger
	// onArm is told of every clock wait once it is armed; tests use it to step the manual clock.
	onArm func(host, kind string, d time.Duration)

	mu     sync.Mutex
	states map[string]Status
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

// New returns a supervisor of a tunnel per host to fanind's listen address; Start runs them.
func New(listen string, hosts []Host, d Deps) *Supervisor {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	s := &Supervisor{listen: listen, hosts: hosts, d: d, log: log, onArm: func(string, string, time.Duration) {},
		states: map[string]Status{}}
	for _, h := range hosts {
		s.states[h.Name] = Status{State: StateDown, Err: ErrNotProbed, Since: d.Clock.Now()}
	}
	return s
}

// Argv is the ssh command of h's tunnel: the host's loopback port forwards to fanind's listen address.
func Argv(h Host, listen string) []string {
	return []string{sshexec.Program, "-N", "-o", "BatchMode=yes", "-o", "ConnectTimeout=" + sshexec.ConnectTimeoutSeconds,
		"-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=" + serverAliveInterval,
		"-o", "ServerAliveCountMax=" + serverAliveCountMax,
		"-R", net.JoinHostPort(loopback, strconv.Itoa(h.Port)) + ":" + forwardTarget(listen), h.Address}
}

// forwardTarget is listen as the control host reaches it: an unspecified address becomes the loopback.
func forwardTarget(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	ip := net.ParseIP(host)
	switch {
	case host == "":
		host = loopback
	case ip != nil && ip.IsUnspecified() && ip.To4() != nil:
		host = loopback
	case ip != nil && ip.IsUnspecified():
		host = net.IPv6loopback.String()
	}
	return net.JoinHostPort(host, port)
}

// Start runs every tunnel until Stop; ctx's values reach the goroutines, its end does not stop them.
func (s *Supervisor) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	for _, h := range s.hosts {
		s.wg.Add(1)
		safego.Go(ctx, s.log, func(ctx context.Context) {
			defer s.wg.Done()
			s.run(ctx, h)
		})
	}
}

// Stop ends every tunnel and waits until each ssh process has ended; a second call returns at once.
func (s *Supervisor) Stop() {
	s.once.Do(func() {
		s.mu.Lock()
		cancel := s.cancel
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		s.wg.Wait()
		s.log.Info("hosttunnel: tunnels stopped", "hosts", len(s.hosts))
	})
}

// State returns host's tunnel status; ok is false for a host without a tunnel.
func (s *Supervisor) State(host string) (Status, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[host]
	return st, ok
}

func (s *Supervisor) set(ctx context.Context, h Host, state State, cause error) {
	s.mu.Lock()
	old := s.states[h.Name]
	since := old.Since
	if old.State != state {
		since = s.d.Clock.Now()
	}
	s.states[h.Name] = Status{State: state, Err: cause, Since: since}
	s.mu.Unlock()
	if old.State != state {
		s.log.InfoContext(ctx, "hosttunnel: tunnel state", "host", h.Name, "state", state, "err", cause)
	}
}

func (s *Supervisor) after(h Host, kind string, d time.Duration) <-chan time.Time {
	ch := s.d.Clock.After(d)
	s.onArm(h.Name, kind, d)
	return ch
}

// run keeps h's tunnel running until ctx ends: each end is followed by the backoff, doubling up to BackoffMax.
func (s *Supervisor) run(ctx context.Context, h Host) {
	wait := BackoffMin
	for {
		started := s.d.Clock.Now()
		err := s.attempt(ctx, h)
		if ctx.Err() != nil {
			return
		}
		if s.d.Clock.Now().Sub(started) >= BackoffMax {
			wait = BackoffMin
		}
		s.set(ctx, h, StateDown, err)
		s.log.WarnContext(ctx, "tunnel restarted", "host", h.Name, "state", StateDown, "err", err, "next_wait", wait)
		select {
		case <-s.after(h, armBackoff, wait):
		case <-ctx.Done():
			return
		}
		wait = min(2*wait, BackoffMax)
	}
}

// attempt runs one tunnel process and probes it until it ends, returning why it ended.
func (s *Supervisor) attempt(ctx context.Context, h Host) error {
	lines, err := s.d.Streamer.Stream(ctx, runtime.Cmd{Argv: Argv(h, s.listen)})
	if err != nil {
		return fmt.Errorf("%w: host %s (%s): start ssh: %w; check ssh is installed on the control host",
			ErrTunnelEnded, h.Name, h.Address, err)
	}
	probe, done := s.after(h, armProbe, ProbeFirst), ctx.Done()
	for {
		select {
		case _, ok := <-lines:
			if !ok {
				return fmt.Errorf("%w: host %s (%s): ssh exited; check the host's ssh access and that tunnel_port %d is free there",
					ErrTunnelEnded, h.Name, h.Address, h.Port)
			}
		case <-probe:
			if err := s.Probe(ctx, h); err != nil {
				s.set(ctx, h, StateDown, err)
			} else {
				s.set(ctx, h, StateUp, nil)
			}
			probe = s.after(h, armProbe, ProbeEvery)
		case <-done:
			probe, done = nil, nil // the killed process ends its stdout; wait for that
		}
	}
}

// Probe asks fanind's health route through h's tunnel, from the host's own loopback.
func (s *Supervisor) Probe(ctx context.Context, h Host) error {
	url := "http://" + net.JoinHostPort(loopback, strconv.Itoa(h.Port)) + healthPath
	r := sshexec.New(s.d.Runner, sshexec.Config{Name: h.Name, Address: h.Address, ControlPath: h.ControlPath})
	_, err := r.Run(ctx, runtime.Cmd{Argv: []string{"curl", "-fsS", "-o", "/dev/null", "--max-time", probeCurlSeconds, url},
		Timeout: ProbeTimeout})
	if err != nil {
		return fmt.Errorf("%w: host %s: %s did not answer: %w; check the tunnel and that curl is on the host",
			ErrProbe, h.Name, url, err)
	}
	return nil
}
