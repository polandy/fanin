package hosthealth

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/hosttunnel"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/version"
)

const (
	hostW1    = "w1"
	build     = "1.4.0"
	answerUp  = `{"version":"1.4.0","tunnel":"ok"}`
	answerOld = `{"version":"1.3.0","tunnel":"down","error":"refused"}`
	answerCut = `{"version":"1.4.0","tunnel":"down","error":"refused"}`
)

var (
	t0        = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	errRecord = errors.New("disk full")
	errProbe  = errors.New("curl: refused")
	w1        = Host{Name: hostW1, Address: "fanin@example.org", FaninPath: "/bin/fanin", Port: 7421}
)

// fakeSSH answers every probe with out or err.
type fakeSSH struct {
	mu    sync.Mutex
	out   string
	err   error
	calls []runtime.Cmd
}

func (f *fakeSSH) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, cmd)
	return runtime.Result{Stdout: []byte(f.out)}, f.err
}

func (f *fakeSSH) set(out string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out, f.err = out, err
}

// fakeTunnel is the tunnel of w1.
type fakeTunnel struct{ err error }

func (f fakeTunnel) State(host string) (hosttunnel.Status, bool) {
	return hosttunnel.Status{Err: f.err}, host == hostW1
}

type rig struct {
	t    *testing.T
	m    *Monitor
	clk  *clock.Manual
	ssh  *fakeSSH
	arms chan time.Duration

	mu      sync.Mutex
	changes []Change
	recErr  error
}

// newRig starts a monitor of w1; its first clock wait is armed when it returns.
func newRig(t *testing.T, tunnel Tunnels) *rig {
	t.Helper()
	r := &rig{t: t, clk: clock.NewManual(t0), ssh: &fakeSSH{out: answerUp}, arms: make(chan time.Duration, 8)}
	r.m = New([]Host{w1}, Deps{Runner: r.ssh, Clock: r.clk, Version: build, Record: r.record, Log: slog.New(slog.DiscardHandler)})
	r.m.onArm = func(_ string, d time.Duration) { r.arms <- d }
	r.m.Start(t.Context(), tunnel)
	t.Cleanup(r.m.Stop)
	return r
}

func (r *rig) record(_ context.Context, c Change) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.recErr != nil {
		return r.recErr
	}
	r.changes = append(r.changes, c)
	return nil
}

func (r *rig) failRecord(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recErr = err
}

// probe runs the armed probe and waits until the next one is armed.
func (r *rig) probe() model.HostHealth {
	r.t.Helper()
	r.clk.Advance(<-r.arms)
	d := <-r.arms
	r.arms <- d
	h, ok := r.m.Health(hostW1)
	if !ok {
		r.t.Fatal("w1 is not probed")
	}
	return h
}

// moves lists the recorded changes as from>to.
func (r *rig) moves() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.changes {
		out = append(out, string(c.From)+">"+string(c.To))
	}
	return out
}

func TestRH28ProbeStates(t *testing.T) {
	cases := []struct {
		name   string
		out    string
		err    error
		tunnel fakeTunnel
		want   model.HostState
		cause  string
	}{
		{"answer_and_tunnel_ok_is_up", answerUp, nil, fakeTunnel{}, model.HostUp, ""},
		{"an_older_failed_tunnel_probe_does_not_count", answerUp, nil, fakeTunnel{errProbe}, model.HostUp, ""},
		{"ssh_failed_is_unreachable", "", &runtime.ExitError{Code: 255}, fakeTunnel{}, model.HostUnreachable, "ssh access"},
		{"no_json_is_unreachable", "motd", nil, fakeTunnel{}, model.HostUnreachable, "unreadable"},
		{"no_version_is_unreachable", `{"tunnel":"ok"}`, nil, fakeTunnel{}, model.HostUnreachable, "unreadable"},
		{"an_unknown_tunnel_word_is_unreachable", `{"version":"1.4.0","tunnel":"maybe"}`, nil, fakeTunnel{}, model.HostUnreachable, "maybe"},
		{"another_version_wins_over_the_tunnel", answerOld, nil, fakeTunnel{}, model.HostVersionMismatch, "1.3.0"},
		{"no_answer_through_the_tunnel_is_tunnel_down", answerCut, nil, fakeTunnel{}, model.HostTunnelDown, "refused"},
		{"an_ended_tunnel_process_is_tunnel_down", answerUp, nil, fakeTunnel{hosttunnel.ErrTunnelEnded}, model.HostTunnelDown, "no running tunnel"},
	}
	for _, c := range cases {
		t.Run("RH-28_"+c.name, func(t *testing.T) {
			r := newRig(t, c.tunnel)
			r.ssh.set(c.out, c.err)
			h := r.probe()
			if h.State != c.want || !strings.Contains(h.Cause, c.cause) || (h.Cause == "") != (c.want == model.HostUp) {
				t.Errorf("health = %+v, want %s with cause %q", h, c.want, c.cause)
			}
		})
	}
}

func TestRH28UnreachableUntilTheFirstProbe(t *testing.T) {
	r := newRig(t, fakeTunnel{})
	h, ok := r.m.Health(hostW1)
	if want := (model.HostHealth{State: model.HostUnreachable, Cause: ErrNotProbed.Error(), Since: t0}); !ok || h != want {
		t.Errorf("health = %+v, %v, want %+v", h, ok, want)
	}
	if _, ok := r.m.Health("other"); ok {
		t.Error("a host nobody probes has a health")
	}
	if _, ok := (*Monitor)(nil).Health(hostW1); ok {
		t.Error("a nil monitor has a health")
	}
	want := model.HostHealth{State: model.HostUp, Since: t0.Add(ProbeFirst)}
	if h := r.probe(); h != want {
		t.Errorf("health = %+v, want %+v", h, want)
	}
	if d := <-r.arms; d != ProbeEvery {
		t.Errorf("next probe in %s, want %s", d, ProbeEvery)
	}
	argv := strings.Join(r.ssh.calls[0].Argv, " ")
	if !strings.HasPrefix(argv, "ssh ") || !strings.Contains(argv, w1.Address) ||
		!strings.Contains(argv, Command) || !strings.Contains(argv, "http://127.0.0.1:7421") {
		t.Errorf("argv = %q, want ssh to %s running %s with the tunnel's URL", argv, w1.Address, Command)
	}
}

func TestRH28EachChangeIsRecordedOnce(t *testing.T) {
	r := newRig(t, fakeTunnel{})
	r.ssh.set("", errProbe)
	r.probe()
	if got := r.moves(); len(got) != 0 {
		t.Fatalf("changes = %v, want none: it was unreachable from the start", got)
	}
	r.ssh.set(answerUp, nil)
	since := r.probe().Since
	if h := r.probe(); h.Since != since {
		t.Errorf("since moved to %s without a change from %s", h.Since, since)
	}
	r.ssh.set(answerCut, nil)
	r.probe()
	want := []string{"unreachable>up", "up>tunnel_down"}
	if d := cmp.Diff(want, r.moves()); d != "" {
		t.Errorf("changes (-want +got):\n%s", d)
	}
}

func TestRH28AFailedRecordIsTriedAgain(t *testing.T) {
	r := newRig(t, fakeTunnel{})
	r.failRecord(errRecord)
	if h := r.probe(); h.State != model.HostUp {
		t.Fatalf("state = %s, want up: the record gates nothing", h.State)
	}
	r.failRecord(nil)
	r.probe()
	if d := cmp.Diff([]string{"unreachable>up"}, r.moves()); d != "" {
		t.Errorf("changes (-want +got):\n%s", d)
	}
}

func TestRH28BuildVersion(t *testing.T) {
	cases := []struct {
		host, daemon string
		same         bool
	}{
		{buildVersion(build, "abc"), buildVersion(build, "def"), true},
		{buildVersion(devVersion, "abc"), buildVersion(devVersion, "abc"), true},
		{buildVersion(devVersion, "abc"), buildVersion(devVersion, "def"), false},
		{buildVersion(devVersion, version.CommitUnknown), buildVersion(devVersion, version.CommitUnknown), false},
	}
	for _, c := range cases {
		if got := sameBuild(c.host, c.daemon); got != c.same {
			t.Errorf("sameBuild(%q, %q) = %v, want %v", c.host, c.daemon, got, c.same)
		}
	}
	if BuildVersion() == "" {
		t.Error("BuildVersion is empty")
	}
}

func TestRH3HealthProbeSharesTheControlConnection(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "ssh", hostW1+".sock")
	for _, tc := range []struct {
		name, path string
		want       []string
	}{
		{"with_control_master", sock, []string{"ControlMaster=auto", "ControlPath=" + sock, "ControlPersist=10m"}},
		{"without_control_master", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := w1
			h.ControlPath = tc.path
			ssh := &fakeSSH{out: answerUp}
			m := New([]Host{h}, Deps{Runner: ssh, Clock: clock.NewManual(t0), Version: build, Log: slog.New(slog.DiscardHandler)})
			if st, err := m.probe(t.Context(), h, fakeTunnel{}); st != model.HostUp || err != nil {
				t.Fatalf("probe = %s, %v, want up", st, err)
			}
			got := slices.DeleteFunc(slices.Clone(ssh.calls[0].Argv), func(a string) bool { return !strings.HasPrefix(a, "Control") })
			if !slices.Equal(got, tc.want) {
				t.Errorf("control options of the probe = %q, want %q", got, tc.want)
			}
		})
	}
}
