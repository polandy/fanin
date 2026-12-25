package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// reconfigure hands cfg to the running scheduler and waits for its answer, letting the loop step meanwhile.
func (h *harness) reconfigure(cfg config.Config) error {
	h.t.Helper()
	res := make(chan error, 1)
	go func() { res <- h.s.Reconfigure(h.t.Context(), cfg) }()
	for {
		select {
		case err := <-res:
			return err
		case <-h.waiting:
		case err := <-h.done:
			h.t.Fatalf("Run returned early: %v", err)
		}
	}
}

// scheduled reports, on the loop, whether the scheduler drives project.
func (h *harness) scheduled(project string) bool {
	h.t.Helper()
	var ok bool
	h.onLoop(func(context.Context) { _, ok = h.s.project(project) })
	return ok
}

func gammaProject(host string) config.Project {
	p := testConfig().Projects[0]
	p.Name, p.Path, p.Host, p.MaxParallel = projGamma, pathGamma, host, 1
	return p
}

func TestReconfigure(t *testing.T) {
	parallel(t)
	t.Run("CR-5_removing_a_project_with_a_live_task_is_refused", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		cfg := testConfig()
		cfg.Projects = cfg.Projects[1:]
		err := h.reconfigure(cfg)
		if !errors.Is(err, ErrLiveTasks) {
			t.Fatalf("Reconfigure = %v, want ErrLiveTasks", err)
		}
		if !h.scheduled(projAlpha) {
			t.Error("alpha left the scheduler although the reload was refused")
		}
		h.quiet()
		if n := len(h.rt.stops()); n != 0 {
			t.Errorf("stops = %d, want none", n)
		}
	})

	t.Run("CR-5_removing_an_idle_project_drops_it_and_keeps_its_queued_tasks", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		cfg := testConfig()
		cfg.Projects = cfg.Projects[1:]
		if err := h.reconfigure(cfg); err != nil {
			t.Fatal(err)
		}
		if h.scheduled(projAlpha) {
			t.Error("alpha is still scheduled")
		}
		h.addTask(ownerTask("a1"))
		h.quiet()
		if got := h.task("a1").State; got != model.TaskQueued || len(h.rt.starts()) != 0 {
			t.Errorf("task = %s, starts = %d; want queued and none", got, len(h.rt.starts()))
		}
	})

	t.Run("CR-6_a_lowered_max_parallel_stops_no_worker_and_starts_none", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		h.startOwner("a2")
		cfg := testConfig()
		cfg.Projects[0].MaxParallel = 1
		if err := h.reconfigure(cfg); err != nil {
			t.Fatal(err)
		}
		h.addTask(ownerTask("a3"))
		h.quiet()
		if n := len(h.rt.stops()); n != 0 {
			t.Errorf("stops = %d, want none", n)
		}
		if got := h.task("a3").State; got != model.TaskQueued || len(h.rt.starts()) != 2 {
			t.Errorf("task a3 = %s, starts = %d; want queued and the two old starts", got, len(h.rt.starts()))
		}
	})

	t.Run("CR-7_a_raised_max_parallel_starts_the_queued_task_next_step", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel = 1
		h := newHarness(t, cfg)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		if got := h.task("a2").State; got != model.TaskQueued {
			t.Fatalf("task a2 = %s before the reload, want queued", got)
		}
		if err := h.reconfigure(testConfig()); err != nil {
			t.Fatal(err)
		}
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CR-8_an_added_project_is_driven_from_the_next_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		g1 := ownerTask("g1")
		g1.Project = projGamma
		h.addTask(g1)
		h.quiet()
		cfg := testConfig()
		cfg.Projects = append(cfg.Projects, gammaProject(config.HostLocal))
		if err := h.reconfigure(cfg); err != nil {
			t.Fatal(err)
		}
		h.until(h.runIn(RunID("g1", 1), model.RunWorking))
		if !h.scheduled(projGamma) || !h.scheduled(projAlpha) {
			t.Error("gamma or alpha is not scheduled")
		}
	})

	t.Run("CR-8_an_added_project_on_an_unwired_remote_host_is_refused", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		cfg := testConfig()
		cfg.Hosts = map[string]config.Host{hostFar: {Name: hostFar, Address: rhFarAddr}}
		cfg.Projects = append(cfg.Projects, gammaProject(hostFar))
		if err := h.reconfigure(cfg); !errors.Is(err, ErrRemoteHost) {
			t.Fatalf("Reconfigure = %v, want ErrRemoteHost", err)
		}
		if h.scheduled(projGamma) {
			t.Error("gamma is scheduled although the reload was refused")
		}
		h.s.d.RemoteHosts = map[string]bool{hostFar: true}
		if err := h.reconfigure(cfg); err != nil {
			t.Fatalf("Reconfigure with the host wired = %v, want nil", err)
		}
		if !h.scheduled(projGamma) {
			t.Error("gamma is not scheduled on its wired host")
		}
	})

	t.Run("CR-8_an_added_project_with_live_tasks_of_an_earlier_fanind_is_refused", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		g1 := ownerTask("g1")
		g1.Project = projGamma
		h.addTask(g1)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "g1", model.TaskRunning, "an earlier fanind")
		})
		cfg := testConfig()
		cfg.Projects = append(cfg.Projects, gammaProject(config.HostLocal))
		if err := h.reconfigure(cfg); !errors.Is(err, ErrLiveTasks) {
			t.Fatalf("Reconfigure = %v, want ErrLiveTasks", err)
		}
		if h.scheduled(projGamma) {
			t.Error("gamma is scheduled although the reload was refused")
		}
	})

	t.Run("CR-5_a_closed_store_refuses_the_reload_and_keeps_the_projects", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		cfg := testConfig()
		cfg.Projects = cfg.Projects[1:]
		if err := h.reconfigure(cfg); err == nil || errors.Is(err, ErrLiveTasks) {
			t.Fatalf("Reconfigure = %v, want the store error", err)
		}
		if !h.scheduled(projAlpha) {
			t.Error("alpha left the scheduler although the store failed")
		}
		h.stop()
		st, err := store.Open(t.Context(), h.path, h.clk, store.WithoutSync())
		if err != nil {
			t.Fatal(err)
		}
		h.st = st
	})

	t.Run("CR-9_a_reload_cancelled_before_the_loop_takes_it_changes_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		busy, gate := make(chan struct{}), make(chan struct{})
		go h.s.post(t.Context(), func(context.Context) { close(busy); <-gate })
		<-busy
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		cfg := testConfig()
		cfg.Projects = cfg.Projects[1:]
		err := h.s.Reconfigure(ctx, cfg)
		close(gate)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Reconfigure = %v, want context.Canceled", err)
		}
		h.quiet()
		if !h.scheduled(projAlpha) {
			t.Error("alpha left the scheduler after a cancelled reload")
		}
	})
}

// signalClock signals each After it arms, so a test fires a deadline only once it is waited on.
type signalClock struct {
	*clock.Manual
	armed chan time.Duration
}

func (c signalClock) After(d time.Duration) <-chan time.Time {
	ch := c.Manual.After(d)
	c.armed <- d
	return ch
}

func TestReconfigureBusy(t *testing.T) {
	t.Run("CR-11_a_loop_that_takes_no_config_within_the_wait_refuses_the_reload", func(t *testing.T) {
		clk := signalClock{Manual: clock.NewManual(epoch), armed: make(chan time.Duration, 1)}
		s, err := New(withRequired(t, Deps{Config: testConfig(), Clock: clk, ReloadWait: time.Minute, Log: slog.New(slog.DiscardHandler)}))
		if err != nil {
			t.Fatal(err)
		}
		before := slices.Clone(s.projects)
		next := testConfig()
		next.Projects = nil
		res := make(chan error, 1)
		go func() { res <- s.Reconfigure(t.Context(), next) }()
		if d := <-clk.armed; d != time.Minute {
			t.Fatalf("reload wait = %s, want the configured minute", d)
		}
		clk.Advance(time.Minute)
		if err := <-res; !errors.Is(err, ErrLoopBusy) {
			t.Fatalf("Reconfigure = %v, want ErrLoopBusy", err)
		}
		if diff := cmp.Diff(before, s.projects); diff != "" {
			t.Errorf("projects changed by a refused reload (-want +got):\n%s", diff)
		}
		if n := s.background.Load(); n != 0 {
			t.Errorf("background = %d, want 0 after the refused reload", n)
		}
	})

	t.Run("CR-11_a_zero_wait_is_the_default", func(t *testing.T) {
		clk := signalClock{Manual: clock.NewManual(epoch), armed: make(chan time.Duration, 1)}
		s, err := New(withRequired(t, Deps{Config: testConfig(), Clock: clk, Log: slog.New(slog.DiscardHandler)}))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		res := make(chan error, 1)
		go func() { res <- s.Reconfigure(ctx, testConfig()) }()
		if d := <-clk.armed; d != ReloadWait {
			t.Errorf("reload wait = %s, want ReloadWait", d)
		}
		cancel()
		if err := <-res; !errors.Is(err, context.Canceled) {
			t.Errorf("Reconfigure = %v, want context.Canceled", err)
		}
	})
}
