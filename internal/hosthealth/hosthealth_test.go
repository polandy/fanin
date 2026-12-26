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
	answerUp  = `{"version":"1.4.0","protocol":6,"tunnel":"ok"}`
	answerOld = `{"version":"1.3.0","protocol":2,"tunnel":"down","error":"refused"}`
	answerCut = `{"version":"1.4.0","protocol":6,"tunnel":"down","error":"refused"}`
)

// The served range the tests inject.
const (
	minProtocol = 3
	maxProtocol = 6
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
	told    []told
	recErr  error
	logs    lockedBuffer
}

// lockedBuffer is a log sink the probe goroutine and the test share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// log writes into the rig, so a test can count the lines.
func (r *rig) log() *slog.Logger { return slog.New(slog.NewTextHandler(&r.logs, nil)) }

// newRig starts a monitor of w1; its first clock wait is armed when it returns.
func newRig(t *testing.T, tunnel Tunnels) *rig {
	t.Helper()
	r := &rig{t: t, clk: clock.NewManual(t0), ssh: &fakeSSH{out: answerUp}, arms: make(chan time.Duration, 8)}
	r.m = New([]Host{w1}, Deps{Runner: r.ssh, Clock: r.clk, Version: build,
		Protocol: maxProtocol, MinProtocol: minProtocol, Record: r.record, Log: r.log()})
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
		{"an_unknown_tunnel_word_is_unreachable", `{"version":"1.4.0","protocol":6,"tunnel":"maybe"}`, nil, fakeTunnel{}, model.HostUnreachable, "maybe"},
		{"a_protocol_out_of_range_wins_over_the_tunnel", answerOld, nil, fakeTunnel{}, model.HostVersionMismatch, "protocol 2"},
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
			m := New([]Host{h}, Deps{Runner: ssh, Clock: clock.NewManual(t0), Version: build,
				Protocol: maxProtocol, MinProtocol: minProtocol, Log: slog.New(slog.DiscardHandler)})
			if st, _, _, err := m.probe(t.Context(), h, 0, fakeTunnel{}); st != model.HostUp || err != nil {
				t.Fatalf("probe = %s, %v, want up", st, err)
			}
			got := slices.DeleteFunc(slices.Clone(ssh.calls[0].Argv), func(a string) bool { return !strings.HasPrefix(a, "Control") })
			if !slices.Equal(got, tc.want) {
				t.Errorf("control options of the probe = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRH41ProbeProtocol(t *testing.T) {
	answer := func(version, protocol, tunnel string) string {
		return `{"version":"` + version + `",` + protocol + `"tunnel":"` + tunnel + `"}`
	}
	cases := []struct {
		name   string
		out    string
		tunnel fakeTunnel
		want   model.HostState
		note   string
		cause  []string
	}{
		{"same_build_at_the_newest_number", answer(build, `"protocol":6,`, TunnelOK), fakeTunnel{}, model.HostUp, "", nil},
		{"other_build_at_the_oldest_number", answer("1.3.0", `"protocol":3,`, TunnelOK), fakeTunnel{}, model.HostUp,
			"other build 1.3.0", nil},
		{"a_plain_dev_build_is_judged_by_its_number", answer(devVersion, `"protocol":4,`, TunnelOK), fakeTunnel{},
			model.HostUp, "other build dev", nil},
		{"no_number", answer(build, "", TunnelOK), fakeTunnel{}, model.HostVersionMismatch, "",
			[]string{"no protocol number", w1.FaninPath}},
		{"a_negative_number", answer(build, `"protocol":-1,`, TunnelOK), fakeTunnel{}, model.HostVersionMismatch, "",
			[]string{"no protocol number", w1.FaninPath}},
		{"below_the_range", answer(build, `"protocol":2,`, TunnelOK), fakeTunnel{}, model.HostVersionMismatch, "",
			[]string{"protocol 2", "3 to 6", w1.FaninPath}},
		{"above_the_range", answer(build, `"protocol":7,`, TunnelOK), fakeTunnel{}, model.HostVersionMismatch, "",
			[]string{"protocol 7", "3 to 6", w1.FaninPath}},
		{"a_number_that_is_a_string", answer(build, `"protocol":"x",`, TunnelOK), fakeTunnel{}, model.HostUnreachable, "",
			[]string{"unreadable"}},
		{"no_version", `{"protocol":6,"tunnel":"ok"}`, fakeTunnel{}, model.HostUnreachable, "", []string{"unreadable"}},
		{"in_range_with_the_tunnel_down", answer("1.3.0", `"protocol":6,`, TunnelDown), fakeTunnel{}, model.HostTunnelDown,
			"", []string{"tunnel_port"}},
		{"in_range_with_an_ended_tunnel", answer("1.3.0", `"protocol":6,`, TunnelOK), fakeTunnel{hosttunnel.ErrTunnelEnded},
			model.HostTunnelDown, "", []string{"no running tunnel"}},
		{"out_of_range_with_the_tunnel_down", answer(build, `"protocol":7,`, TunnelDown), fakeTunnel{},
			model.HostVersionMismatch, "", []string{"protocol 7"}},
	}
	for _, c := range cases {
		t.Run("RH-41_"+c.name, func(t *testing.T) {
			r := newRig(t, c.tunnel)
			r.ssh.set(c.out, nil)
			h := r.probe()
			if h.State != c.want || h.Note != c.note || (h.Cause == "") != (c.want == model.HostUp) {
				t.Errorf("health = %+v, want %s with note %q", h, c.want, c.note)
			}
			for _, part := range c.cause {
				if !strings.Contains(h.Cause, part) {
					t.Errorf("cause = %q, want it to contain %q", h.Cause, part)
				}
			}
		})
	}
}

func TestRH42NoteChangeAppendsNoEvent(t *testing.T) {
	const otherBuild = `{"version":"1.3.0","protocol":4,"tunnel":"ok"}`
	r := newRig(t, fakeTunnel{})
	if h := r.probe(); h.Note != "" {
		t.Fatalf("note = %q, want none for the same build", h.Note)
	}
	r.ssh.set(otherBuild, nil)
	r.probe()
	if h := r.probe(); h.State != model.HostUp || h.Note != "other build 1.3.0" || h.Cause != "" {
		t.Errorf("health = %+v, want up with the note", h)
	}
	if d := cmp.Diff([]string{"unreachable>up"}, r.moves()); d != "" {
		t.Errorf("changes (-want +got):\n%s", d)
	}
	logged := func() int { return strings.Count(r.logs.String(), `note="other build 1.3.0"`) }
	if got := logged(); got != 1 {
		t.Errorf("the note was logged %d times, want once:\n%s", got, r.logs.String())
	}
	r.ssh.set(answerUp, nil)
	if h := r.probe(); h.Note != "" {
		t.Errorf("note = %q, want none after the same build is back", h.Note)
	}
}
