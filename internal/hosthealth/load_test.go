package hosthealth

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	diskWork  = "/srv/work"
	diskTrees = "/srv/trees"
	oldAnswer = `{"version":"1.3.0","protocol":1,"tunnel":"ok"}`
	newAnswer = `{"version":"1.4.0","protocol":2,"tunnel":"ok","load":{"os":"linux","arch":"amd64","cores":4}}`
)

// newLoadRig serves protocols 1 and 2 and measures two disks on w1.
func newLoadRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, clk: clock.NewManual(t0), ssh: &fakeSSH{out: oldAnswer}, arms: make(chan time.Duration, 8)}
	h := w1
	h.Disks = []string{diskWork, diskTrees}
	r.m = New([]Host{h}, Deps{Runner: r.ssh, Clock: r.clk, Version: build, Protocol: 2, MinProtocol: 1,
		Record: r.record, Log: r.log()})
	r.m.onArm = func(_ string, d time.Duration) { r.arms <- d }
	r.m.Start(t.Context(), fakeTunnel{})
	t.Cleanup(r.m.Stop)
	return r
}

// disksAsked reports whether the newest probe carried the --disk flags.
func (r *rig) disksAsked() bool {
	r.ssh.mu.Lock()
	defer r.ssh.mu.Unlock()
	argv := strings.Join(r.ssh.calls[len(r.ssh.calls)-1].Argv, " ")
	asked := strings.Contains(argv, "--disk")
	if asked && (!strings.Contains(argv, diskWork) || !strings.Contains(argv, diskTrees) || strings.Count(argv, "--disk") != 2) {
		r.t.Errorf("argv = %q, want one --disk per path", argv)
	}
	return asked
}

func TestLD5AnOlderHostStaysUpAndIsNeverAskedForDisks(t *testing.T) {
	r := newLoadRig(t)
	for range 3 {
		if h := r.probe(); h.State != model.HostUp {
			t.Fatalf("state = %s (%s), want up", h.State, h.Cause)
		}
		if r.disksAsked() {
			t.Fatal("an older fanin was sent --disk")
		}
		if got, ok := r.m.Load(hostW1); ok {
			t.Fatalf("load = %+v, want none", got)
		}
	}
}

func TestLD5AnUpgradedHostIsAskedForDisksOnTheNextProbe(t *testing.T) {
	r := newLoadRig(t)
	r.probe()
	r.ssh.set(newAnswer, nil)
	r.probe()
	if r.disksAsked() {
		t.Fatal("--disk sent before the host's new number was seen")
	}
	if got, ok := r.m.Load(hostW1); !ok || got.Cores == nil || *got.Cores != 4 {
		t.Fatalf("load = %+v, %v, want the reading", got, ok)
	}
	r.probe()
	if !r.disksAsked() {
		t.Fatal("no --disk on the probe after the upgrade")
	}
}

func TestLD5AFailedProbeForgetsTheLastAnswer(t *testing.T) {
	cases := []struct {
		name, out string
		err       error
	}{
		{"ssh_failed", "", errProbe},
		{"an_unreadable_answer", "motd", nil},
	}
	for _, c := range cases {
		t.Run("LD-5_"+c.name, func(t *testing.T) {
			r := newLoadRig(t)
			r.ssh.set(newAnswer, nil)
			r.probe()
			r.probe()
			if !r.disksAsked() {
				t.Fatal("no --disk for a new host")
			}
			// The host is set back to the older build, which refuses the flag.
			r.ssh.set(c.out, c.err)
			r.probe()
			if _, ok := r.m.Load(hostW1); ok {
				t.Error("a failed probe kept the last reading")
			}
			r.ssh.set(oldAnswer, nil)
			if h := r.probe(); h.State != model.HostUp || r.disksAsked() {
				t.Errorf("state = %s, --disk %v, want up without --disk", h.State, r.disksAsked())
			}
		})
	}
}

func TestLD5AnUnreadableLoadIsLoggedAndChangesNoState(t *testing.T) {
	r := newLoadRig(t)
	r.ssh.set(newAnswer, nil)
	r.probe()
	r.ssh.set(`{"version":"1.4.0","protocol":2,"tunnel":"ok","load":{"cores":"four"}}`, nil)
	if h := r.probe(); h.State != model.HostUp || h.Cause != "" {
		t.Errorf("health = %+v, want up", h)
	}
	if got, ok := r.m.Load(hostW1); ok {
		t.Errorf("load = %+v, want none", got)
	}
	if logs := r.logs.String(); !strings.Contains(logs, "load reading") || !strings.Contains(logs, "host=w1") {
		t.Errorf("logs = %s, want the unreadable load of w1", logs)
	}
}

func TestLD5NoLoadOfAHostThatIsNotProbed(t *testing.T) {
	m := New(nil, Deps{Runner: &fakeSSH{}, Clock: clock.NewManual(t0), Log: slog.New(slog.DiscardHandler)})
	for _, mon := range []*Monitor{m, nil} {
		if _, ok := mon.Load("other"); ok {
			t.Error("a load for a host nobody probes")
		}
	}
}
