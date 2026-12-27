package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/quota"
)

const (
	kindEndpoint = "local-model"
	hostUnlisted = "nowhere"
)

// endpointPinned adds an endpoint kind served by host and makes it alpha's worker kind.
func endpointPinned(host string) func(*config.Config) {
	return func(cfg *config.Config) {
		cfg.WorkerKinds[kindEndpoint] = config.WorkerKind{Runtime: config.RuntimeHerdr, Models: []string{modelSonnet},
			DefaultModel: modelSonnet, Endpoint: &config.Endpoint{Host: host, MaxSessions: 4}}
		cfg.Projects[0].WorkerKind = kindEndpoint
	}
}

func endpointHarness(t *testing.T, hosts []string, states map[string]model.HostState, pinned string) *harness {
	t.Helper()
	h := spreadHarness(t, hosts, states)
	endpointPinned(pinned)(&h.cfg)
	return h
}

// TestLD33AnEndpointKindStartsOnlyOnItsHost covers SCENARIOS LD-33.
func TestLD33AnEndpointKindStartsOnlyOnItsHost(t *testing.T) {
	parallel(t)
	t.Run("LD-33_every_task_goes_to_the_pinned_host_however_busy", func(t *testing.T) {
		h := endpointHarness(t, []string{hostFar, hostNext}, bothUp(), hostNext)
		h.start()
		h.startOwner("a1")
		h.startOwner("a2")
		h.startOwner("a3")
		if diff := cmp.Diff([]string{hostNext, hostNext, hostNext}, h.hostsOf("a1", "a2", "a3")); diff != "" {
			t.Errorf("hosts of the tasks (-want +got):\n%s", diff)
		}
	})
	for name, c := range map[string]struct {
		hosts  []string
		states map[string]model.HostState
		pinned string
		kind   model.WaitKind
		want   string
	}{
		"LD-33_pinned_host_down": {[]string{hostFar, hostNext},
			map[string]model.HostState{hostFar: model.HostUp, hostNext: model.HostUnreachable}, hostNext, model.WaitHost,
			"host far does not serve the endpoint of kind local-model, host next does; host next unreachable"},
		"LD-33_pinned_host_unknown": {[]string{hostFar, hostNext}, bothUp(), hostUnlisted, model.WaitHostFull,
			"host far does not serve the endpoint of kind local-model, host nowhere does, which project alpha does not list; " +
				"host next does not serve the endpoint of kind local-model, host nowhere does, which project alpha does not list"},
		"LD-33_one_host_project_elsewhere": {[]string{hostFar}, map[string]model.HostState{hostFar: model.HostUp}, hostNext, model.WaitHostFull,
			"host far does not serve the endpoint of kind local-model, host next does, which project alpha does not list"},
	} {
		t.Run(name, func(t *testing.T) {
			h := endpointHarness(t, c.hosts, c.states, c.pinned)
			h.start()
			h.addTask(ownerTask("a1"))
			h.until(func() bool { return len(h.waitsOf("a1", c.kind)) == 1 })
			h.quiet()
			if diff := cmp.Diff([]string{c.want}, h.waitsOf("a1", c.kind)); diff != "" {
				t.Errorf("waits of a1 (-want +got):\n%s", diff)
			}
			if got := h.task("a1"); got.State != model.TaskQueued || got.Host != "" || len(h.runs("a1")) != 0 {
				t.Errorf("a1 = %s on %q with %d runs, want queued without a host or a run", got.State, got.Host, len(h.runs("a1")))
			}
		})
	}
}

// TestLD33AKeptTaskNeverMovesToItsEndpoint covers SCENARIOS LD-33 and LD-26.
func TestLD33AKeptTaskNeverMovesToItsEndpoint(t *testing.T) {
	cfg := testConfig()
	endpointPinned(hostNext)(&cfg)
	d := &Deps{Config: cfg}
	p := cfg.Projects[0]
	for name, c := range map[string]struct {
		task model.Task
		host string
		want PlaceReasonKind
	}{
		"its_host":            {model.Task{}, hostNext, ""},
		"another_host":        {model.Task{}, hostFar, PlaceEndpoint},
		"control_host":        {model.Task{}, config.HostLocal, PlaceEndpoint},
		"kept_elsewhere":      {model.Task{Host: hostFar}, hostFar, PlaceEndpoint},
		"plain_kind_anywhere": {model.Task{WorkerKind: kindCC}, hostFar, ""},
	} {
		t.Run("LD-33_"+name, func(t *testing.T) {
			if got := d.Unfit(p, c.task, c.host); got.Kind != c.want {
				t.Errorf("Unfit = %+v, want kind %q", got, c.want)
			}
		})
	}
}

// TestLD33ARunSpecOffItsEndpointHostIsRefused covers SCENARIOS LD-33: a step that asks no placement fails closed.
func TestLD33ARunSpecOffItsEndpointHostIsRefused(t *testing.T) {
	h := endpointHarness(t, []string{hostFar, hostNext}, bothUp(), hostNext)
	h.start()
	h.onLoop(func(ctx context.Context) {
		_, _, err := h.s.spec(ctx, onHost(h.alpha(), hostFar), ownerTask("a1"), "", "", "")
		if !errors.Is(err, ErrWorkerKind) || !strings.Contains(err.Error(), "host next does") {
			t.Errorf("spec on %s = %v, want ErrWorkerKind naming host %s", hostFar, err, hostNext)
		}
	})
}

// TestLD33APickedTaskOffItsEndpointHostCostsNoPick covers SCENARIOS LD-33 and LD-15.
func TestLD33APickedTaskOffItsEndpointHostCostsNoPick(t *testing.T) {
	h := endpointHarness(t, []string{hostFar}, map[string]model.HostState{hostFar: model.HostUp}, hostNext)
	picks := make(chan struct{}, 1)
	h.pk.during = func() { picks <- struct{}{} }
	h.start()
	h.addTask(pickTask("a1"))
	h.until(func() bool { return len(h.waitsOf("a1", model.WaitHostFull)) == 1 })
	h.quiet()
	if len(picks) != 0 || len(h.runs("a1")) != 0 {
		t.Errorf("a1: %d picks and %d runs, want none", len(picks), len(h.runs("a1")))
	}
}

// quotaToEndpoint is usageConfig whose quota fallback is an endpoint kind served by pinned.
func quotaToEndpoint(pinned string) config.Config {
	cfg := usageConfig(config.QuotaCandidate{Kind: kindEndpoint, Model: modelSonnet})
	worker := cfg.Projects[0].WorkerKind
	endpointPinned(pinned)(&cfg)
	cfg.Projects[0].WorkerKind = worker
	return cfg
}

// TestLD33AnUnhostedQuotaFallbackIsNotKept covers SCENARIOS LD-33 and QD-6: the task starts once its own quota is back.
func TestLD33AnUnhostedQuotaFallbackIsNotKept(t *testing.T) {
	h, u := usageHarness(t, quotaToEndpoint(hostUnlisted))
	now := h.clk.Now()
	week := now.Add(7 * 24 * time.Hour)
	u.set(kindCC, reading(90, now.Add(planReset), 10, week), nil)
	h.start()
	h.addTask(ownerTask("a1"))
	h.planned("a1", 1)
	h.quiet()
	h.assertHeld("a1")
	u.set(kindCC, reading(10, now.Add(3*planReset), 10, week), nil)
	h.clk.Advance(quota.ReadEvery)
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	if got := h.events("a1", model.EventModelQuotaFallback); len(got) != 0 {
		t.Errorf("model_quota_fallback = %q, want none for a fallback no host takes", got)
	}
}

// TestLD33AQuotaFallbackRefusedAfterItsPickIsForgotten covers SCENARIOS LD-33: the pinned host goes down during the pick.
func TestLD33AQuotaFallbackRefusedAfterItsPickIsForgotten(t *testing.T) {
	h := spreadHarness(t, []string{config.HostLocal, hostNext}, bothUp(), func(p *config.Project) {
		p.QuotaFallback = []config.QuotaCandidate{{Kind: kindEndpoint, Model: modelSonnet}}
	})
	quotaCfg := quotaToEndpoint(hostNext)
	h.cfg.WorkerKinds = quotaCfg.WorkerKinds
	u := newFakeUsage()
	h.usageReader = u
	now := h.clk.Now()
	week := now.Add(7 * 24 * time.Hour)
	u.set(kindCC, reading(90, now.Add(planReset), 10, week), nil)
	h.pk.during = func() {
		h.far.mu.Lock()
		defer h.far.mu.Unlock()
		h.far.states[hostNext] = model.HostUnreachable
	}
	h.start()
	h.addTask(pickTask("a1"))
	h.until(func() bool { return len(h.events("a1", model.EventModelQuotaFallback)) == 1 })
	h.quiet()
	h.assertHeld("a1")
	u.set(kindCC, reading(10, now.Add(3*planReset), 10, week), nil)
	h.clk.Advance(quota.ReadEvery)
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	if got := h.run(RunID("a1", 1)).Worker.Host; got != "" {
		t.Errorf("run on %q, want the control host", got)
	}
}

// TestLD33TheSpreadKeepsAKeptTaskOffAnEndpointElsewhere covers SCENARIOS LD-33 with several hosts.
func TestLD33TheSpreadKeepsAKeptTaskOffAnEndpointElsewhere(t *testing.T) {
	h := endpointHarness(t, []string{hostFar, hostNext}, bothUp(), hostNext)
	h.start()
	got, err := h.placeOf(model.Task{ID: "a1", Host: hostFar})
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "" || len(got.Candidates) != 2 || got.Candidates[0].Reason.Kind != PlaceEndpoint {
		t.Errorf("placement = %+v, want no host and %s refused as %s", got, hostFar, PlaceEndpoint)
	}
}

// TestLD33AHandoverOffTheEndpointHostGoesToTheOwner covers SCENARIOS LD-33: the spent run does not stay live.
func TestLD33AHandoverOffTheEndpointHostGoesToTheOwner(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
	h.start()
	run := h.startOwner("a1")
	h.onLoop(func(ctx context.Context) {
		kind := h.s.d.Config.WorkerKinds[kindCC]
		kind.Endpoint = &config.Endpoint{Host: hostNext}
		h.s.d.Config.WorkerKinds[kindCC] = kind
		if err := h.s.handOver(ctx, h.s.projects[0], run, "spent", model.RolloverStall, model.TaskPaused); err != nil {
			t.Errorf("handOver: %v", err)
		}
	})
	h.quiet()
	if n, got := len(h.runs("a1")), h.task("a1").State; n != 1 || got != model.TaskPaused {
		t.Errorf("a1 = %s with %d runs, want paused with the one run", got, n)
	}
}
