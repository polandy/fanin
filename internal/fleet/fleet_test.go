package fleet

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	hcrt "github.com/polandy/fanin/internal/runtime/hc"
)

var t0 = time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

const (
	hostBox   = "box"
	hostOrch  = "orch"
	hostname  = "daemon-host"
	lsLocal   = "hc ls --json"
	lsBox     = "hc exec --on box hc ls --json"
	lsOrch    = "hc exec --on orch hc ls --json"
	errNoSSH  = "ssh: connect to host box: Connection timed out"
	answerOne = `{"terminals":[
	  {"address":"t1","agent":"fish","state":"live"},
	  {"address":"t2","agent":"claude-code","name":"p-1-r1","state":"live","status":"working"},
	  {"address":"t3","agent":"claude-code","name":"owner-pane","state":"live","status":"blocked"}]}`
)

// fakeHC answers by the joined argv and counts the calls per argv.
type fakeHC struct {
	mu      sync.Mutex
	answers map[string]string
	fails   map[string]error
	calls   map[string]int
	timeout map[string]time.Duration
}

func newFakeHC() *fakeHC {
	return &fakeHC{answers: map[string]string{}, fails: map[string]error{}, calls: map[string]int{}, timeout: map[string]time.Duration{}}
}

func (f *fakeHC) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	key := strings.Join(cmd.Argv, " ")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[key]++
	f.timeout[key] = cmd.Timeout
	if err := f.fails[key]; err != nil {
		return runtime.Result{}, err
	}
	return runtime.Result{Stdout: []byte(f.answers[key])}, nil
}

func (f *fakeHC) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[key]
}

func newFleet(t *testing.T, cfg config.Config, hc *fakeHC, clk clock.Clock) *Fleet {
	t.Helper()
	known := func(context.Context) ([]Managed, error) {
		return []Managed{{Host: config.HostLocal, Agent: "p-1-r1", Project: "p", TaskID: "p-1"}}, nil
	}
	return New(Deps{Config: cfg, Runner: hc, Clock: clk, Managed: known, Hostname: func() (string, error) { return hostname, nil },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
}

func names(hosts []wire.Host) []string {
	var out []string
	for _, h := range hosts {
		out = append(out, h.Name)
	}
	return out
}

// see SCENARIOS UI-24: no hosts.yaml still shows the daemon's own host with its agents.
func TestEmptyHostsYamlListsLocal(t *testing.T) {
	t.Run("UI-24_empty_hosts_yaml_lists_local_with_its_runs", func(t *testing.T) {
		hc := newFakeHC()
		hc.answers[lsLocal] = answerOne
		hosts, err := newFleet(t, config.Config{}, hc, clock.NewManual(t0)).Hosts(context.Background())
		if err != nil {
			t.Fatalf("Hosts: %v", err)
		}
		want := []wire.Host{{Name: config.HostLocal, Label: hostname, Local: true, Workers: []wire.Worker{
			{Agent: "p-1-r1", Project: "p", Session: "t2", Status: hcrt.StatusWorking, Kind: wire.WorkerManaged, TaskID: "p-1"},
			{Agent: "owner-pane", Session: "t3", Status: hcrt.StatusBlocked, Kind: wire.WorkerOwner, WaitingOwner: true},
		}}}
		if diff := cmp.Diff(want, hosts); diff != "" {
			t.Errorf("hosts (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS UI-24: local first, then hosts.yaml by name, observe marked.
func TestRemoteAndObserveHostsFollowLocal(t *testing.T) {
	t.Run("UI-24_remote_and_observe_hosts_follow_local", func(t *testing.T) {
		hc := newFakeHC()
		hc.answers[lsLocal] = `{"terminals":[]}`
		hc.answers[lsBox] = `{"terminals":[{"address":"b1","agent":"claude-code","name":"b-1","state":"live","status":"idle"}]}`
		hc.answers[lsOrch] = answerOne
		cfg := config.Config{Hosts: map[string]config.Host{
			hostOrch: {Name: hostOrch, Address: "o.example.com", Observe: true},
			hostBox:  {Name: hostBox, Address: "b.example.com"},
		}}
		hosts, err := newFleet(t, cfg, hc, clock.NewManual(t0)).Hosts(context.Background())
		if err != nil {
			t.Fatalf("Hosts: %v", err)
		}
		if diff := cmp.Diff([]string{config.HostLocal, hostBox, hostOrch}, names(hosts)); diff != "" {
			t.Errorf("order (-want +got):\n%s", diff)
		}
		if hosts[1].Observe || !hosts[2].Observe || hosts[1].Local || !hosts[0].Local {
			t.Errorf("flags: %+v", hosts)
		}
		if len(hosts[1].Workers) != 1 || hosts[1].Workers[0].Kind != wire.WorkerOwner {
			t.Errorf("box workers = %+v, want its one owner session (no run of the daemon lives there)", hosts[1].Workers)
		}
		if len(hosts[2].Workers) != 2 {
			t.Errorf("orch workers = %+v, want 2", hosts[2].Workers)
		}
	})
}

// see SCENARIOS UI-25: an ssh failure marks one host with the error.
func TestUnreachableHostIsMarkedAndTheRestServed(t *testing.T) {
	t.Run("UI-25_unreachable_host_is_marked_and_the_rest_served", func(t *testing.T) {
		hc := newFakeHC()
		hc.answers[lsLocal] = answerOne
		hc.fails[lsBox] = errors.New(errNoSSH)
		cfg := config.Config{Hosts: map[string]config.Host{hostBox: {Name: hostBox, Address: "b"}}}
		hosts, err := newFleet(t, cfg, hc, clock.NewManual(t0)).Hosts(context.Background())
		if err != nil {
			t.Fatalf("Hosts: %v", err)
		}
		if len(hosts) != 2 || hosts[0].Warning != "" || len(hosts[0].Workers) != 2 {
			t.Fatalf("local = %+v, want it served", hosts)
		}
		if !strings.Contains(hosts[1].Warning, errNoSSH) || len(hosts[1].Workers) != 0 {
			t.Errorf("box = %+v, want the error as warning and no workers", hosts[1])
		}
		if got := hc.timeout[lsBox]; got != HostTimeout {
			t.Errorf("timeout = %s, want %s", got, HostTimeout)
		}
	})
}

// see SCENARIOS UI-25: a snapshot inside the TTL asks no host again.
func TestHostAnswerIsCachedForTheTTL(t *testing.T) {
	t.Run("UI-25_host_answer_is_cached_for_the_ttl", func(t *testing.T) {
		hc := newFakeHC()
		hc.answers[lsLocal] = answerOne
		hc.fails[lsBox] = errors.New(errNoSSH)
		cfg := config.Config{Hosts: map[string]config.Host{hostBox: {Name: hostBox, Address: "b"}}}
		clk := clock.NewManual(t0)
		f := newFleet(t, cfg, hc, clk)
		for range 3 {
			if _, err := f.Hosts(context.Background()); err != nil {
				t.Fatalf("Hosts: %v", err)
			}
		}
		if hc.count(lsLocal) != 1 || hc.count(lsBox) != 1 {
			t.Errorf("calls local=%d box=%d, want 1 each inside the TTL", hc.count(lsLocal), hc.count(lsBox))
		}
		clk.Advance(CacheTTL)
		if _, err := f.Hosts(context.Background()); err != nil {
			t.Fatalf("Hosts: %v", err)
		}
		if hc.count(lsLocal) != 2 || hc.count(lsBox) != 2 {
			t.Errorf("calls local=%d box=%d, want 2 each after the TTL", hc.count(lsLocal), hc.count(lsBox))
		}
	})
}

// see SCENARIOS UI-25: an answer that is no terminal list marks the host.
func TestHostAnswerIsNotAListIsAnError(t *testing.T) {
	t.Run("UI-25_answer_that_is_no_list_marks_the_host", func(t *testing.T) {
		hc := newFakeHC()
		hc.answers[lsLocal] = "not json"
		hosts, err := newFleet(t, config.Config{}, hc, clock.NewManual(t0)).Hosts(context.Background())
		if err != nil {
			t.Fatalf("Hosts: %v", err)
		}
		if !strings.Contains(hosts[0].Warning, lsLocal) {
			t.Errorf("warning = %q, want it to name the command", hosts[0].Warning)
		}
	})
}
