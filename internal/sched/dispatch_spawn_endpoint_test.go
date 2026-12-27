package sched

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/triage"
)

const (
	kindLocal  = "local"
	aliasCoder = "coder"
	localURL   = "http://127.0.0.1:8080"
)

var (
	localEndpoint = config.Endpoint{BaseURL: localURL, Models: map[string]string{aliasCoder: "qwen"},
		KeyFile: "/srv/key", ConfigDir: "/srv/claude-local"}
	wantEndpoint = &runtime.Endpoint{BaseURL: localURL, Model: "qwen", KeyFile: "/srv/key",
		ConfigDir: "/srv/claude-local"}
)

// withEndpoint adds the endpoint kind to cfg and makes it the picker's.
func withEndpoint(cfg config.Config) config.Config {
	cfg.WorkerKinds[kindLocal] = config.WorkerKind{Runtime: config.RuntimeHerdr, Models: []string{aliasCoder},
		DefaultModel: aliasCoder, Endpoint: &localEndpoint}
	cfg.Picker.Kind, cfg.Picker.Model = kindLocal, aliasCoder
	return cfg
}

// see SCENARIOS MC-18, MC-24, MC-25
func TestEndpointKindRuns(t *testing.T) {
	parallel(t)
	t.Run("MC-18_worker_and_picker_get_the_endpoint_of_their_kind", func(t *testing.T) {
		cfg := withEndpoint(testConfig())
		cfg.Projects[0].WorkerKind = kindLocal
		h := newHarness(t, cfg)
		h.pk.res = pick.Result{Task: flakyTask}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		got := h.rt.starts()[0]
		if diff := cmp.Diff(wantEndpoint, got.Endpoint); diff != "" || got.Model != aliasCoder {
			t.Errorf("run model %q, endpoint (-want +got):\n%s", got.Model, diff)
		}
		h.pk.mu.Lock()
		defer h.pk.mu.Unlock()
		if diff := cmp.Diff(wantEndpoint, h.pk.reqs[0].Endpoint); diff != "" {
			t.Errorf("pick endpoint (-want +got):\n%s", diff)
		}
	})
	t.Run("MC-18_a_plan_run_gets_the_endpoint_of_the_worker_kind", func(t *testing.T) {
		cfg := withEndpoint(testConfig())
		cfg.Projects[0].WorkerKind = kindLocal
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
		h := newHarness(t, cfg)
		h.withOwner()
		h.planner = pl
		h.start()
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		if diff := cmp.Diff(wantEndpoint, pl.requests()[0].Endpoint); diff != "" {
			t.Errorf("plan endpoint (-want +got):\n%s", diff)
		}
	})
	t.Run("MC-18_a_triage_gets_the_endpoint_of_the_picker_kind", func(t *testing.T) {
		cfg := withEndpoint(mergeConfig())
		cfg.Projects[0].Budgets.FixRoundsPerRun, cfg.Projects[0].Budgets.MaxRunsPerTask = 4, 4
		cfg.Projects[0].ModelRules = config.ModelRules{Upgrade: modelOpus}
		r := prRig(t, cfg, redPR())
		tr := &fakeTriager{res: triage.Result{Class: triage.ClassBrief, Diagnosis: diagVague}}
		r.triager = tr
		r.start()
		r.twoRoundsThenRed()
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if diff := cmp.Diff(wantEndpoint, tr.requests()[0].Endpoint); diff != "" {
			t.Errorf("triage endpoint (-want +got):\n%s", diff)
		}
	})
	t.Run("MC-24_a_refused_key_file_fails_the_task_with_the_reason", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.startErr = fmt.Errorf("%w: /srv/key is empty", runtime.ErrEndpointKey)
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.events("a1", model.EventTaskState); !strings.Contains(got[len(got)-1], "/srv/key is empty") {
			t.Errorf("task detail = %q, want the reason", got[len(got)-1])
		}
	})
	t.Run("MC-24_a_model_the_endpoint_does_not_name_is_left_empty_so_the_start_is_refused", func(t *testing.T) {
		if err := endpointOf(withEndpoint(testConfig()), kindLocal, modelOpus).Ready(false); err == nil {
			t.Error("Ready = nil, want the missing model")
		}
	})
	t.Run("MC-24_the_run_knows_a_host_other_than_this_one", func(t *testing.T) {
		cfg := withEndpoint(testConfig())
		for host, want := range map[string]string{"": "", config.HostLocal: "", "worker-b": "worker-b"} {
			e := localEndpoint
			e.Host = host
			kind := cfg.WorkerKinds[kindLocal]
			kind.Endpoint = &e
			cfg.WorkerKinds[kindLocal] = kind
			if got := endpointOf(cfg, kindLocal, aliasCoder).Host; got != want {
				t.Errorf("endpoint.host %q gives the run host %q, want %q", host, got, want)
			}
		}
	})
	t.Run("MC-25_a_kind_without_an_endpoint_gets_none", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Task: flakyTask}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.pk.mu.Lock()
		defer h.pk.mu.Unlock()
		if got := h.rt.starts()[0]; got.Endpoint != nil || h.pk.reqs[0].Endpoint != nil {
			t.Errorf("run endpoint %v, pick endpoint %v; want none", got.Endpoint, h.pk.reqs[0].Endpoint)
		}
	})
}
