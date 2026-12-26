package hosttunnel

import (
	"context"
	"errors"
	"go/build"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
)

const (
	addrA  = "fanin@example.org"
	listen = "127.0.0.1:7420"
)

var (
	errProbe = errors.New("curl: connection refused")
	errSpawn = errors.New("fork failed")
	t0       = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	hostA    = Host{Name: "w1", Address: addrA, Port: 7421}
	hostB    = Host{Name: "w2", Address: "w2.example.org", Port: 7422}
)

// proc is one fake tunnel process: the test ends it with exit, or the supervisor's ctx kills it.
type proc struct {
	argv  []string
	ctx   context.Context
	exit  chan struct{}
	lines chan string
}

// fakeStreamer hands every started process to the test; with hold set, a killed process closes its stdout only
// once release is closed.
type fakeStreamer struct {
	starts  chan *proc
	killed  chan string
	release chan struct{}
	mu      sync.Mutex
	errs    []error
}

func newStreamer() *fakeStreamer {
	return &fakeStreamer{starts: make(chan *proc, 16), killed: make(chan string, 16)}
}

func (f *fakeStreamer) Stream(ctx context.Context, cmd runtime.Cmd) (<-chan string, error) {
	f.mu.Lock()
	var err error
	if len(f.errs) > 0 {
		err, f.errs = f.errs[0], f.errs[1:]
	}
	release := f.release
	f.mu.Unlock()
	p := &proc{argv: cmd.Argv, ctx: ctx, exit: make(chan struct{}), lines: make(chan string)}
	f.starts <- p
	if err != nil {
		return nil, err
	}
	go func() {
		select {
		case <-p.exit:
		case <-ctx.Done():
			f.killed <- cmd.Argv[len(cmd.Argv)-1]
			if release != nil {
				<-release
			}
		}
		close(p.lines)
	}()
	return p.lines, nil
}

// fakeRunner answers the probes: nil, or the next queued error.
type fakeRunner struct {
	mu    sync.Mutex
	errs  []error
	calls [][]string
}

func (f *fakeRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, cmd.Argv)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return runtime.Result{}, err
	}
	return runtime.Result{}, nil
}

func (f *fakeRunner) fail(errs ...error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs = append(f.errs, errs...)
}

type armed struct {
	host string
	kind string
	wait time.Duration
}

type rig struct {
	s       *Supervisor
	clk     *clock.Manual
	streams *fakeStreamer
	runner  *fakeRunner
	arms    chan armed
}

func newRig(t *testing.T, hosts ...Host) *rig {
	t.Helper()
	return newRigStreams(t, newStreamer(), hosts...)
}

// newRigStreams starts a supervisor over streams, which the test prepares before the first start.
func newRigStreams(t *testing.T, streams *fakeStreamer, hosts ...Host) *rig {
	t.Helper()
	r := &rig{clk: clock.NewManual(t0), streams: streams, runner: &fakeRunner{}, arms: make(chan armed, 64)}
	r.s = New("0.0.0.0:7420", hosts, Deps{Streamer: r.streams, Runner: r.runner, Clock: r.clk,
		Log: slog.New(slog.DiscardHandler)})
	r.s.onArm = func(host, kind string, d time.Duration) { r.arms <- armed{host, kind, d} }
	r.s.Start(context.Background())
	t.Cleanup(r.s.Stop)
	return r
}

func (r *rig) started(t *testing.T) *proc {
	t.Helper()
	return <-r.streams.starts
}

func (r *rig) wantArm(t *testing.T, kind string, wait time.Duration) {
	t.Helper()
	if got := <-r.arms; got.kind != kind || got.wait != wait {
		t.Fatalf("armed %s %s, want %s %s", got.kind, got.wait, kind, wait)
	}
}

// see SCENARIOS RH-13
func TestRH13ArgvBindsLoopbackOnly(t *testing.T) {
	got := Argv(hostA, "0.0.0.0:7420")
	want := []string{"ssh", "-N", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-R", "127.0.0.1:7421:127.0.0.1:7420", addrA}
	if d := cmp.Diff(want, got); d != "" {
		t.Fatalf("argv (-want +got):\n%s", d)
	}
	for i, a := range got {
		if a == "-R" && !strings.HasPrefix(got[i+1], loopback+":") {
			t.Fatalf("-R %s binds more than the host's loopback", got[i+1])
		}
	}
}

func TestRH13ForwardTarget(t *testing.T) {
	for _, tc := range []struct{ listen, want string }{
		{listen, listen},
		{":7420", listen},
		{"0.0.0.0:7420", listen},
		{"[::]:7420", "[::1]:7420"},
		{"203.0.113.5:7420", "203.0.113.5:7420"},
		{"localhost:7420", "localhost:7420"},
		{"garbage", "garbage"},
	} {
		t.Run(tc.listen, func(t *testing.T) {
			if got := forwardTarget(tc.listen); got != tc.want {
				t.Fatalf("forwardTarget(%q) = %q, want %q", tc.listen, got, tc.want)
			}
		})
	}
}

// see SCENARIOS RH-13
func TestRH13OneTunnelPerHost(t *testing.T) {
	r := newRig(t, hostA, hostB)
	seen := map[string]bool{}
	for range 2 {
		p := r.started(t)
		seen[p.argv[len(p.argv)-1]] = true
	}
	if d := cmp.Diff(map[string]bool{addrA: true, "w2.example.org": true}, seen); d != "" {
		t.Fatalf("tunnels (-want +got):\n%s", d)
	}
}

// see SCENARIOS RH-14
func TestRH14RestartAfterBackoffDownMeanwhile(t *testing.T) {
	r := newRig(t, hostA)
	p := r.started(t)
	r.wantArm(t, armProbe, ProbeFirst)
	close(p.exit)
	r.wantArm(t, armBackoff, BackoffMin)
	st, ok := r.s.State(hostA.Name)
	if !ok || st.State != StateDown || !errors.Is(st.Err, ErrTunnelEnded) {
		t.Fatalf("state in backoff = %+v %v, want down with ErrTunnelEnded", st, ok)
	}
	r.clk.Advance(BackoffMin - time.Second)
	select {
	case <-r.streams.starts:
		t.Fatal("restarted before the backoff passed")
	default:
	}
	r.clk.Advance(time.Second)
	if p2 := r.started(t); p2 == nil {
		t.Fatal("no restart after the backoff")
	}
	if st, _ := r.s.State(hostA.Name); st.State != StateDown {
		t.Fatalf("state before the first probe = %s, want down", st.State)
	}
}

// see SCENARIOS RH-14
func TestRH14BackoffDoublesToCap(t *testing.T) {
	r := newRig(t, hostA)
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second,
		160 * time.Second, BackoffMax, BackoffMax}
	for _, w := range want {
		p := r.started(t)
		r.wantArm(t, armProbe, ProbeFirst)
		close(p.exit)
		r.wantArm(t, armBackoff, w)
		r.clk.Advance(w)
	}
}

// see SCENARIOS RH-14
func TestRH14BackoffResetsAfterLongUptime(t *testing.T) {
	r := newRig(t, hostA)
	p := r.started(t)
	r.wantArm(t, armProbe, ProbeFirst)
	close(p.exit)
	r.wantArm(t, armBackoff, BackoffMin)
	r.clk.Advance(BackoffMin)
	p = r.started(t)
	r.wantArm(t, armProbe, ProbeFirst)
	close(p.exit)
	r.wantArm(t, armBackoff, 2*BackoffMin)
	r.clk.Advance(2 * BackoffMin)
	p = r.started(t)
	r.wantArm(t, armProbe, ProbeFirst)
	r.clk.Advance(BackoffMax)
	r.wantArm(t, armProbe, ProbeEvery)
	close(p.exit)
	r.wantArm(t, armBackoff, BackoffMin)
}

// see SCENARIOS RH-15
func TestRH15StateTransitions(t *testing.T) {
	r := newRig(t, hostA)
	st, ok := r.s.State(hostA.Name)
	if !ok || st.State != StateDown || !errors.Is(st.Err, ErrNotProbed) || !st.Since.Equal(t0) {
		t.Fatalf("state at start = %+v %v, want down, not probed, since start", st, ok)
	}
	if _, ok := r.s.State("elsewhere"); ok {
		t.Fatal("State of a host without a tunnel reported ok")
	}
	p := r.started(t)
	r.wantArm(t, armProbe, ProbeFirst)
	r.clk.Advance(ProbeFirst)
	r.wantArm(t, armProbe, ProbeEvery)
	st, _ = r.s.State(hostA.Name)
	if st.State != StateUp || st.Err != nil || !st.Since.Equal(t0.Add(ProbeFirst)) {
		t.Fatalf("state after a good probe = %+v, want up since %s", st, t0.Add(ProbeFirst))
	}
	r.runner.fail(errProbe)
	r.clk.Advance(ProbeEvery)
	r.wantArm(t, armProbe, ProbeEvery)
	st, _ = r.s.State(hostA.Name)
	if st.State != StateDown || !errors.Is(st.Err, ErrProbe) || !errors.Is(st.Err, errProbe) {
		t.Fatalf("state after a failed probe = %+v, want down with the probe error", st)
	}
	r.clk.Advance(ProbeEvery)
	r.wantArm(t, armProbe, ProbeEvery)
	if st, _ := r.s.State(hostA.Name); st.State != StateUp {
		t.Fatalf("state after the probe answers again = %s, want up", st.State)
	}
	close(p.exit)
	r.wantArm(t, armBackoff, BackoffMin)
	if st, _ := r.s.State(hostA.Name); st.State != StateDown {
		t.Fatalf("state after the exit = %s, want down", st.State)
	}
}

// see SCENARIOS RH-15
func TestRH15ProbeHitsHealthOverTheHostLoopback(t *testing.T) {
	r := newRig(t, hostA)
	r.started(t)
	r.wantArm(t, armProbe, ProbeFirst)
	r.clk.Advance(ProbeFirst)
	r.wantArm(t, armProbe, ProbeEvery)
	r.runner.mu.Lock()
	defer r.runner.mu.Unlock()
	if len(r.runner.calls) != 1 {
		t.Fatalf("probe calls = %d, want 1", len(r.runner.calls))
	}
	argv := r.runner.calls[0]
	if argv[0] != "ssh" || !strings.Contains(argv[len(argv)-1], "'http://127.0.0.1:7421/api/v1/health'") ||
		argv[len(argv)-3] != hostA.Address {
		t.Fatalf("probe argv = %q, want ssh to %s running curl of the health route on the tunnel port", argv, hostA.Address)
	}
}

// see SCENARIOS RH-14
func TestRH14StartFailureBacksOff(t *testing.T) {
	streams := newStreamer()
	streams.errs = []error{errSpawn}
	r := newRigStreams(t, streams, hostA)
	r.started(t)
	r.wantArm(t, armBackoff, BackoffMin)
	st, _ := r.s.State(hostA.Name)
	if st.State != StateDown || !errors.Is(st.Err, errSpawn) || !errors.Is(st.Err, ErrTunnelEnded) {
		t.Fatalf("state after a failed start = %+v, want down with the start error", st)
	}
	r.clk.Advance(BackoffMin)
	r.started(t)
}

// see SCENARIOS RH-13
func TestRH13DrainStopsEveryTunnelAndWaits(t *testing.T) {
	streams := newStreamer()
	release := make(chan struct{})
	streams.release = release
	r := newRigStreams(t, streams, hostA, hostB)
	r.started(t)
	r.started(t)
	r.wantArm(t, armProbe, ProbeFirst)
	r.wantArm(t, armProbe, ProbeFirst)
	stopped := make(chan struct{})
	go func() { r.s.Stop(); close(stopped) }()
	killed := map[string]bool{<-r.streams.killed: true, <-r.streams.killed: true}
	if len(killed) != 2 {
		t.Fatalf("killed %v, want both tunnels", killed)
	}
	select {
	case <-stopped:
		t.Fatal("Stop returned before the tunnel processes ended")
	default:
	}
	close(release)
	<-stopped
	select {
	case p := <-r.streams.starts:
		t.Fatalf("a tunnel started after Stop: %q", p.argv)
	default:
	}
	r.s.Stop() // a second Stop is a no-op
}

// see SCENARIOS RH-3
func TestRH3ProbeSharesTheControlConnection(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "ssh", "w1.sock")
	h := hostA
	h.ControlPath = sock
	r := newRig(t, h)
	p := r.started(t)
	if slices.ContainsFunc(p.argv, func(a string) bool { return strings.HasPrefix(a, "ControlMaster=") }) {
		t.Errorf("tunnel argv %q shares a connection, want its own", p.argv)
	}
	r.wantArm(t, armProbe, ProbeFirst)
	r.clk.Advance(ProbeFirst)
	r.wantArm(t, armProbe, ProbeEvery)
	r.runner.mu.Lock()
	defer r.runner.mu.Unlock()
	if !slices.Contains(r.runner.calls[0], "ControlPath="+sock) {
		t.Errorf("probe argv = %q, want the control path", r.runner.calls[0])
	}
}

// A tunnel exit cannot end a run or free a slot: the supervisor reaches neither the scheduler nor the store.
// see SCENARIOS RH-15
func TestRH15SupervisorCannotTouchRuns(t *testing.T) {
	pkg, err := build.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pkg.Imports, "github.com/polandy/fanin/internal/runtime") {
		t.Fatalf("imports = %q, want the runtime package listed", pkg.Imports)
	}
	for _, banned := range []string{"sched", "store", "owner", "report"} {
		if slices.Contains(pkg.Imports, "github.com/polandy/fanin/internal/"+banned) {
			t.Errorf("hosttunnel imports internal/%s: a tunnel exit must not reach runs", banned)
		}
	}
}
