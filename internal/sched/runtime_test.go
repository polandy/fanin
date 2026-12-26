package sched

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// TestWorkerRuntimeHC17 covers SCENARIOS HC-17: the project's worker_runtime goes into the spec, and a run keeps
// the runtime it started in across a restart and a config switch.
func TestWorkerRuntimeHC17(t *testing.T) {
	parallel(t)
	t.Run("HC-17_project_on_hc_starts_hc_and_resumes_in_hc_after_the_switch_back", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].WorkerRuntime = config.WorkerRuntimeHC
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		if specs := h.rt.starts(); len(specs) != 1 || specs[0].Runtime != runtime.RuntimeHC {
			t.Fatalf("specs = %+v, want one on %s", specs, runtime.RuntimeHC)
		}
		if got := h.run(run.ID).Worker.Runtime; got != runtime.RuntimeHC {
			t.Errorf("stored worker runtime = %q, want %q", got, runtime.RuntimeHC)
		}
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.stop()
		all, err := h.st.ArmedTimers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error { return disarm(ctx, tx, all[:1]) })
		h.cfg.Projects[0].WorkerRuntime = config.WorkerRuntimeHerdr
		h.restart()
		obs := h.rt.observes()
		want := []string{runtime.RuntimeHC}
		var got []string
		for _, o := range obs {
			got = append(got, o.Runtime)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("observed runtimes after the restart (-want +got):\n%s", diff)
		}
	})
	t.Run("HC-17_default_project_spec_names_no_runtime", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		if specs := h.rt.starts(); len(specs) != 1 || specs[0].Runtime != "" {
			t.Errorf("specs = %+v, want the default runtime", specs)
		}
	})
}
