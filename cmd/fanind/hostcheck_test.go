package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/storetest"
)

const checkCommand = "go version"

// The fixture hosts and projects: project far on host-a, project near on this host.
const (
	loadHost    = "host-a"
	loadRemote  = "far"
	loadLocal   = "near"
	loadWorkdir = "/srv/work-a"
	loadAddress = "a.example.org"
	otherHost   = "host-b"
)

// checkConfig is a config with project far on host-a and project near on this host.
func checkConfig() config.Config {
	return config.Config{
		Hosts: map[string]config.Host{loadHost: {Name: loadHost, Address: loadAddress, Workdir: loadWorkdir, TunnelPort: 7421}},
		Projects: []config.Project{
			{Name: loadRemote, Loop: config.LoopFanin, Host: loadHost, Path: "/srv/clones/far", MaxParallel: 9},
			{Name: loadLocal, Loop: config.LoopFanin, Path: "/srv/near/repo", WorktreeDir: thTrees, MaxParallel: 2},
		}}
}

// twoCheckHosts is checkConfig with project far listing host-a and host-b.
func twoCheckHosts() config.Config {
	cfg := checkConfig()
	b := cfg.Hosts[loadHost]
	b.Name, b.TunnelPort = otherHost, 7422
	cfg.Hosts[otherHost] = b
	cfg.Projects[0].Hosts = []string{loadHost, otherHost}
	return cfg
}

// checkRunner answers every host_check with err and counts them.
type checkRunner struct {
	mu     sync.Mutex
	stderr string
	err    error
	ran    []string
}

func (r *checkRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ran = append(r.ran, cmd.Dir+": "+cmd.Argv[len(cmd.Argv)-1])
	var exit *runtime.ExitError
	if errors.As(r.err, &exit) {
		exit.StderrTail = r.stderr
	}
	return runtime.Result{Stderr: []byte(r.stderr)}, r.err
}

func (r *checkRunner) answer(stderr string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stderr, r.err = stderr, err
}

func (r *checkRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.ran)
}

type checkRig struct {
	c           *hostChecks
	live        *config.Live
	clk         *clock.Manual
	far, near   *checkRunner
	mu          sync.Mutex
	health      model.HostHealth
	noRunnerErr error
}

func (r *checkRig) set(state model.HostState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.health = model.HostHealth{State: state, Since: r.clk.Now()}
}

// newCheckRig has project far on host-a and project near on this host, both with a host_check.
func newCheckRig() *checkRig {
	cfg := checkConfig()
	for i := range cfg.Projects {
		cfg.Projects[i].HostCheck = checkCommand
	}
	cfg.Projects[1].Host = config.HostLocal
	r := &checkRig{live: config.NewLive(cfg), clk: clock.NewManual(t0), far: &checkRunner{}, near: &checkRunner{}}
	r.c = newHostChecks(hostCheckDeps{Config: r.live, Local: r.near, Clock: r.clk, Log: slog.New(slog.DiscardHandler),
		Runner: func(string) (runtime.Runner, error) { return r.far, r.noRunnerErr },
		Health: func(string) (model.HostHealth, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.health, r.health.State != ""
		}})
	return r
}

func (r *checkRig) result(project, host string) sched.HostCheck {
	p, _ := r.live.Current().Project(project)
	return r.c.Result(p, host)
}

// see SCENARIOS LD-16: the check runs once the host is up and again after it was down; until then nothing is known.
func TestLD16TheCheckRunsWhenTheHostComesUp(t *testing.T) {
	r, passed := newCheckRig(), sched.HostCheck{State: sched.HostCheckPassed}
	step := func() { r.c.step(t.Context(), loadHost) }
	step()
	if n := r.far.count(); n != 0 || r.result(loadRemote, loadHost) != (sched.HostCheck{}) {
		t.Errorf("%d checks on a host nobody probed yet, result %+v; want none and unknown", n, r.result(loadRemote, loadHost))
	}
	r.set(model.HostUp)
	step()
	step()
	if d := cmp.Diff([]string{loadWorkdir + ": " + checkCommand}, r.far.ran); d != "" {
		t.Errorf("checks (-want +got):\n%s", d)
	}
	if got := r.result(loadRemote, loadHost); got != passed {
		t.Errorf("result = %+v, want passed", got)
	}
	select {
	case <-r.c.changed:
	default:
		t.Error("the scheduler is not told of the result")
	}
	r.clk.Advance(time.Minute)
	r.set(model.HostUnreachable)
	step()
	if got := r.result(loadRemote, loadHost); got.State != sched.HostCheckUnknown || r.far.count() != 1 {
		t.Errorf("result while down = %+v after %d checks, want unknown after 1", got, r.far.count())
	}
	r.clk.Advance(time.Minute)
	r.set(model.HostUp)
	if got := r.result(loadRemote, loadHost); got.State != sched.HostCheckUnknown {
		t.Errorf("result right after it came up = %+v, want unknown until the check ran", got)
	}
	step()
	if got := r.result(loadRemote, loadHost); got != passed || r.far.count() != 2 {
		t.Errorf("result = %+v after %d checks, want passed after 2", got, r.far.count())
	}
	cfg := r.live.Current()
	cfg.Projects = append([]config.Project(nil), cfg.Projects...)
	cfg.Projects[0].HostCheck = "make toolchain"
	r.live.Set(cfg)
	if got := r.result(loadRemote, loadHost); got.State != sched.HostCheckUnknown {
		t.Errorf("result of another command = %+v, want unknown", got)
	}
	step()
	if got := r.result(loadRemote, loadHost); got != passed || r.far.count() != 3 {
		t.Errorf("result = %+v after %d checks, want the new command passed", got, r.far.count())
	}
}

// see SCENARIOS LD-16: a check that cannot be run is unknown, never a verdict, and both are tried again.
func TestLD16AFailedOrUnknownCheck(t *testing.T) {
	exit := func(code int) error { return &runtime.ExitError{Argv: []string{"sh"}, Code: code} }
	for _, c := range []struct {
		name, stderr string
		err          error
		noRunner     error
		want         sched.HostCheckState
		detail       string
	}{
		{name: "LD-16_failed", stderr: "sh: go: not found\nmore", err: exit(127), want: sched.HostCheckFailed, detail: "sh: go: not found"},
		{name: "LD-16_ssh_failed", stderr: "Connection refused", err: exit(sshexec.ExitConnect), detail: "Connection refused"},
		{name: "LD-16_not_run", err: errors.New("garbled answer"), detail: "garbled"},
		{name: "LD-16_no_runner", noRunner: errors.New("no address"), detail: "no address"},
		{name: "LD-16_long_line", stderr: strings.Repeat("x", 2*hostCheckLine), err: exit(1), want: sched.HostCheckFailed,
			detail: strings.Repeat("x", hostCheckLine)},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newCheckRig()
			r.noRunnerErr = c.noRunner
			r.far.answer(c.stderr, c.err)
			r.set(model.HostUp)
			r.c.step(t.Context(), loadHost)
			got := r.result(loadRemote, loadHost)
			if got.State != c.want || !strings.Contains(got.Detail, c.detail) || strings.Contains(got.Detail, "more") ||
				len(got.Detail) > hostCheckLine {
				t.Errorf("result = %+v, want state %q with %q", got, c.want, c.detail)
			}
			r.noRunnerErr = nil
			r.far.answer("", nil)
			r.clk.Advance(hostCheckRetry - time.Second)
			r.c.step(t.Context(), loadHost)
			if again := r.result(loadRemote, loadHost); again != got {
				t.Errorf("result before the retry = %+v, want %+v kept", again, got)
			}
			r.clk.Advance(time.Second)
			r.c.step(t.Context(), loadHost)
			if again := r.result(loadRemote, loadHost); again.State != sched.HostCheckPassed {
				t.Errorf("result after the retry = %+v, want passed", again)
			}
		})
	}
	t.Run("LD-16_a_check_cut_by_the_stop_leaves_no_result", func(t *testing.T) {
		r := newCheckRig()
		r.set(model.HostUp)
		ctx, cancel := context.WithCancel(t.Context())
		r.c.d.Runner = func(string) (runtime.Runner, error) { cancel(); return r.far, nil }
		r.c.step(ctx, loadHost)
		if got := r.result(loadRemote, loadHost); got.State != sched.HostCheckUnknown || r.far.count() != 1 {
			t.Errorf("result = %+v after %d checks, want unknown after 1", got, r.far.count())
		}
	})
}

// see SCENARIOS LD-16: this host is checked at the start, a worker host as soon as a probe finds it up.
func TestLD16TheLoopChecksEachHost(t *testing.T) {
	r := newCheckRig()
	stepped := map[string]chan struct{}{loadHost: make(chan struct{}), config.HostLocal: make(chan struct{})}
	r.c.stepped = func(host string) { stepped[host] <- struct{}{} }
	stop := startHostChecks(t.Context(), newLoops(func(error) {}, slog.New(slog.DiscardHandler)), r.c)
	<-stepped[loadHost]
	<-stepped[config.HostLocal]
	if got := r.result(loadLocal, config.HostLocal); got.State != sched.HostCheckPassed || r.far.count() != 0 {
		t.Errorf("local = %+v with %d checks on %s, want passed and none", got, r.far.count(), loadHost)
	}
	if d := cmp.Diff([]string{"/srv/near/repo: " + checkCommand}, r.near.ran); d != "" {
		t.Errorf("checks on this host (-want +got):\n%s", d)
	}
	r.set(model.HostUp)
	r.c.Probed(loadHost)
	<-stepped[loadHost]
	if got := r.result(loadRemote, loadHost); got.State != sched.HostCheckPassed {
		t.Errorf("%s = %+v, want passed after the probe", loadHost, got)
	}
	r.clk.Advance(hosthealth.ProbeEvery)
	<-stepped[loadHost]
	<-stepped[config.HostLocal]
	stop()
}

// see SCENARIOS LD-15: the first platform of a host wakes the scheduler, a repeated one does not; every probe asks for
// the host's checks.
func TestLD15TheFirstPlatformWakesTheScheduler(t *testing.T) {
	c := newCheckRig().c
	woken := func() bool {
		select {
		case <-c.changed:
			return true
		default:
			return false
		}
	}
	platform := &hosthealth.Platform{OS: osDarwin, Arch: archARM64, Cores: 16}
	told := informed(c)
	told(t.Context(), loadHost, platform, true)
	if !woken() {
		t.Error("the first platform does not wake the scheduler")
	}
	told(t.Context(), loadHost, platform, true)
	if woken() {
		t.Error("the same platform wakes the scheduler again")
	}
	select {
	case <-c.wakes[loadHost]:
	default:
		t.Error("the probe asks for no check")
	}
	told(t.Context(), loadHost, nil, false)
	if woken() {
		t.Error("a host that says nothing wakes the scheduler")
	}
	informed(nil)(t.Context(), loadHost, platform, true)
}

// see SCENARIOS LD-12: every listed host gets its tunnel, probe, run-file host and RemoteHosts entry.
func TestLD12EveryListedHostIsWired(t *testing.T) {
	cfg := twoCheckHosts()
	for name, h := range cfg.Hosts {
		h.FaninPath = remoteFanin
		cfg.Hosts[name] = h
	}
	got := map[string][]string{}
	for _, h := range tunnelHosts(cfg) {
		got["tunnel"] = append(got["tunnel"], h.Name)
	}
	for _, h := range healthHosts(cfg) {
		got["probe"] = append(got["probe"], h.Name)
	}
	remotes := remoteHosts(cfg, &checkRunner{})
	wired := wiredHosts(remotes)
	for _, name := range []string{loadHost, otherHost} {
		if _, ok := remotes[name]; ok {
			got["run files"] = append(got["run files"], name)
		}
		if wired[name] {
			got["scheduler"] = append(got["scheduler"], name)
		}
	}
	both := []string{loadHost, otherHost}
	if d := cmp.Diff(map[string][]string{"tunnel": both, "probe": both, "run files": both, "scheduler": both}, got); d != "" {
		t.Errorf("hosts per part (-want +got):\n%s", d)
	}
}

// see SCENARIOS LD-15 and LD-16: the running daemon hands probes to the checks, runs their loop and gives the
// scheduler what they know.
func TestLD16TheDaemonWiresTheHostChecks(t *testing.T) {
	cfg, err := config.Load(faninConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	log, r := slog.New(slog.DiscardHandler), newCheckRig()
	d := deps{getenv: func(string) string { return "" }, clock: r.clk, runner: testutil.NewRecordingRunner(t),
		workers: func(config.Config, *slog.Logger) (runtime.WorkerRuntime, sched.Picker) {
			return idleWorkers{}, idleWorkers{}
		},
		loops: newLoops(func(error) {}, log), checks: r.c}
	sd, err := schedDeps(cfg, nil, nil, log, d)
	if err != nil {
		t.Fatal(err)
	}
	if sd.HostPlatform == nil || sd.HostCheck == nil || sd.HostChanged == nil {
		t.Fatalf("HostPlatform, HostCheck, HostChanged set = %v, %v, %v; want all", sd.HostPlatform != nil,
			sd.HostCheck != nil, sd.HostChanged != nil)
	}
	r.set(model.HostUp)
	hp := healthDeps(storetest.Open(t, r.clk), log, d)
	if hp.Informed == nil {
		t.Fatal("the monitor deps have no platform seam")
	}
	hp.Informed(t.Context(), loadHost, &hosthealth.Platform{OS: "darwin", Arch: "arm64", Cores: 16}, true)
	select {
	case <-sd.HostChanged:
	default:
		t.Error("the first platform does not wake the scheduler")
	}
	if len(r.c.wakes[loadHost]) != 1 {
		t.Error("the probe asks for no check")
	}
	far, _ := r.live.Current().Project(loadRemote)
	if got := sd.HostCheck(far, loadHost); got.State != sched.HostCheckUnknown {
		t.Errorf("check before the loops run = %+v, want unknown", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	checked := make(chan string, 8)
	r.c.stepped = func(host string) {
		select {
		case checked <- host:
		case <-ctx.Done():
		}
	}
	stop := startHostLoops(ctx, d)
	for seen := map[string]bool{}; !seen[loadHost] || !seen[config.HostLocal]; {
		seen[<-checked] = true
	}
	if got := sd.HostCheck(far, loadHost); got.State != sched.HostCheckPassed {
		t.Errorf("check of %s = %+v, want passed", loadHost, got)
	}
	select {
	case <-sd.HostChanged:
	default:
		t.Error("a new result does not wake the scheduler")
	}
	cancel()
	stop()
}
