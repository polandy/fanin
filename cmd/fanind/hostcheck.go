package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
)

const (
	// hostCheckRetry is the wait before a host_check that did not pass runs again on a host that stays up.
	hostCheckRetry = 5 * time.Minute
	// hostCheckLine is how many characters of the first output line are kept.
	hostCheckLine = 200
)

// hostCheckDeps are the seams of hostChecks.
type hostCheckDeps struct {
	Config config.Source
	// Runner is the runner of a worker host, Local that of this one.
	Runner func(host string) (runtime.Runner, error)
	Local  runtime.Runner
	// Health is a worker host's health; this host has none and is always up.
	Health func(host string) (model.HostHealth, bool)
	Clock  clock.Clock
	Log    *slog.Logger
}

// hostChecks runs each project's host_check on the hosts it lists and keeps the results in memory
// (docs/dev/spec/placement.md, The host check). A result counts for the command that gave it and until the host was down.
type hostChecks struct {
	d hostCheckDeps
	// wakes ask the loop of a host for a look at it, changed tells the scheduler of a new result.
	wakes   map[string]chan struct{}
	changed chan struct{}
	// stepped is told of every look of a loop; tests use it.
	stepped func(host string)

	mu      sync.Mutex
	results map[hostCheckKey]hostCheckResult
}

type hostCheckKey struct{ project, host string }

type hostCheckResult struct {
	sched.HostCheck
	command string
	// upSince is when the host became up, zero for this host; at is when the check ended.
	upSince, at time.Time
}

// newHostChecks are the checks on this host and on every one cfg probes.
func newHostChecks(d hostCheckDeps) *hostChecks {
	c := &hostChecks{d: d, wakes: map[string]chan struct{}{config.HostLocal: make(chan struct{}, 1)},
		changed: make(chan struct{}, 1), stepped: func(string) {}, results: map[hostCheckKey]hostCheckResult{}}
	for _, h := range tunnelHosts(d.Config.Current()) {
		c.wakes[h.Name] = make(chan struct{}, 1)
	}
	return c
}

// hostChecksOf are the checks of the running daemon; they read the health of d.hosts, which is set later.
func hostChecksOf(live config.Source, log *slog.Logger, d *deps) *hostChecks {
	return newHostChecks(hostCheckDeps{Config: live, Runner: hostRunners(live, runnerOf(*d)), Local: runnerOf(*d),
		Health: func(host string) (model.HostHealth, bool) { return d.hosts.Health(host) }, Clock: d.clock, Log: log})
}

// startHostChecks runs one loop per host, so that a slow host holds up no other; the returned func stops them with the
// checks they run and waits for their end.
func startHostChecks(ctx context.Context, l *loops, c *hostChecks) func() {
	ctx, cancel := context.WithCancel(ctx)
	var done []<-chan struct{}
	for host := range c.wakes {
		done = append(done, l.Go(ctx, loopHostCheck, func(ctx context.Context) { c.run(ctx, host) }))
	}
	return func() {
		cancel()
		for _, d := range done {
			<-d
		}
	}
}

// startHostLoops runs the loops that keep the load and the host_check results of the hosts, until the returned func.
func startHostLoops(ctx context.Context, d deps) func() {
	stopLoads, stopChecks := startHostLoads(ctx, d.loops, d.loads), startHostChecks(ctx, d.loops, d.checks)
	return func() {
		stopChecks()
		stopLoads()
	}
}

// Probed asks for a look at host, which may have a new health. It never blocks.
func (c *hostChecks) Probed(host string) { poke(c.wakes[host]) }

// poke leaves one token in ch, unless one waits there; a nil ch takes none.
func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (c *hostChecks) run(ctx context.Context, host string) {
	for {
		c.step(ctx, host)
		tick := c.d.Clock.After(hostload.ProbeInterval)
		c.stepped(host)
		select {
		case <-ctx.Done():
			return
		case <-c.wakes[host]:
		case <-tick:
		}
	}
}

// upSince is when host became up; ok is false while it is not.
func (c *hostChecks) upSince(host string) (since time.Time, ok bool) {
	if host == config.HostLocal {
		return time.Time{}, true
	}
	h, ok := c.d.Health(host)
	return h.Since, ok && h.Up()
}

// step runs each host_check that is due on host: one without a result for its command since the host came up, and one
// that did not pass hostCheckRetry ago.
func (c *hostChecks) step(ctx context.Context, host string) {
	cfg := c.d.Config.Current()
	for _, p := range faninProjects(cfg) {
		since, up := c.upSince(host)
		if !up || ctx.Err() != nil {
			return
		}
		if p.HostCheck == "" || !slices.Contains(p.HostNames(), host) {
			continue
		}
		key := hostCheckKey{p.Name, host}
		c.mu.Lock()
		r, ok := c.results[key]
		c.mu.Unlock()
		if ok && r.command == p.HostCheck && r.upSince.Equal(since) &&
			(r.State == sched.HostCheckPassed || c.d.Clock.Now().Sub(r.at) < hostCheckRetry) {
			continue
		}
		r = hostCheckResult{HostCheck: c.check(ctx, cfg, p, host), command: p.HostCheck, upSince: since, at: c.d.Clock.Now()}
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		c.results[key] = r
		c.mu.Unlock()
		if r.State != sched.HostCheckPassed {
			c.d.Log.WarnContext(ctx, "fanind: host_check did not pass; no task of the project starts there", "project", p.Name,
				"host", host, "known", r.State == sched.HostCheckFailed, "detail", r.Detail)
		}
		poke(c.changed)
	}
}

// check runs p's host_check on host.
func (c *hostChecks) check(ctx context.Context, cfg config.Config, p config.Project, host string) sched.HostCheck {
	runner := c.d.Local
	if host != config.HostLocal {
		var err error
		if runner, err = c.d.Runner(host); err != nil {
			return sched.HostCheck{Detail: err.Error()}
		}
	}
	line, err := doctor.RunHostCheck(ctx, runner, cfg, p, host)
	if err == nil {
		return sched.HostCheck{State: sched.HostCheckPassed}
	}
	detail := []rune(forge.Redact(line))
	out := sched.HostCheck{Detail: string(detail[:min(len(detail), hostCheckLine)])}
	if errors.Is(err, doctor.ErrHostCheckFailed) {
		out.State = sched.HostCheckFailed
	}
	return out
}

// Result is the last result of p's host_check on host (sched.Deps.HostCheck): unknown until the command it has now ran
// there since the host came up.
func (c *hostChecks) Result(p config.Project, host string) sched.HostCheck {
	since, up := c.upSince(host)
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.results[hostCheckKey{p.Name, host}]
	if !ok || !up || r.command != p.HostCheck || !r.upSince.Equal(since) {
		return sched.HostCheck{}
	}
	return r.HostCheck
}
