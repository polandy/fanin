package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const heldNudge = "nudge " + string(prompt.NudgeStall)

var errStep = errors.New("step failed")

// fakeHosts is the health of hostFar as the test sets it; with states it is the health of each host named there, and
// no other host is probed.
type fakeHosts struct {
	mu     sync.Mutex
	state  model.HostState
	states map[string]model.HostState
}

func (f *fakeHosts) Health(host string) (model.HostHealth, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.states != nil {
		state, ok := f.states[host]
		return model.HostHealth{State: state}, ok
	}
	return model.HostHealth{State: f.state}, host == hostFar
}

// farFiles prepares the run files of a remote project as those of a local one: no ssh in these tests.
type farFiles struct{ RunFiles }

func (f farFiles) Prepare(ctx context.Context, p config.Project, run model.Run, env map[string]string) (RunPaths, error) {
	p.Host = config.HostLocal
	return f.RunFiles.Prepare(ctx, p, run, env)
}

type farFeed struct{}

func (farFeed) Feed(context.Context, config.Project, string, ...string) error { return nil }

// moveFar gives alpha the health of hostFar and moves it there in hc, unless the config already runs it there.
func (h *harness) moveFar() {
	if h.far == nil {
		return
	}
	h.s.d.Hosts, h.s.d.Files = h.far, farFiles{h.files}
	if p := &h.s.projects[0]; !isRemote(*p) && len(p.Hosts) == 0 {
		p.Host, p.WorkerRuntime = hostFar, config.WorkerRuntimeHC
		h.s.d.BaseFeed = farFeed{}
	}
}

// farHarness is a harness whose project alpha runs on hostFar in state.
func farHarness(t *testing.T, state model.HostState) *harness {
	t.Helper()
	h := newHarness(t, testConfig())
	h.far = &fakeHosts{state: state}
	h.withOwner()
	h.start()
	return h
}

// setFar moves hostFar to state and lets the loop handle it.
func (h *harness) setFar(state model.HostState) {
	h.t.Helper()
	h.moveHost(state)
	h.quiet()
}

// moveHost moves hostFar to state and wakes the loop with the host_state event, as the monitor does.
func (h *harness) moveHost(state model.HostState) {
	h.t.Helper()
	h.far.mu.Lock()
	was := h.far.state
	h.far.state = state
	h.far.mu.Unlock()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHostState, Attrs: model.Attrs{model.AttrHost: hostFar,
			model.AttrHostWas: string(was), model.AttrHostState: string(state)}})
		return err
	})
}

// hostWaits lists the details of id's queue_waiting events of kind host.
func (h *harness) hostWaits(id model.TaskID) []string {
	h.t.Helper()
	return h.waitsOf(id, model.WaitHost)
}

func (h *harness) waitsOf(id model.TaskID, kind model.WaitKind) []string {
	h.t.Helper()
	var out []string
	for _, ev := range h.eventsOf(id, model.EventQueueWaiting) {
		if ev.Attrs[model.AttrKind] == string(kind) {
			out = append(out, ev.Detail)
		}
	}
	return out
}

func (h *harness) unknown(id model.RunID) bool {
	h.t.Helper()
	var unknown bool
	h.onLoop(func(context.Context) {
		w := h.s.watched[id]
		unknown = w != nil && w.unknown
	})
	return unknown
}

func TestHostGateHoldsStarts(t *testing.T) {
	parallel(t)
	for _, state := range []model.HostState{model.HostTunnelDown, model.HostUnreachable, model.HostVersionMismatch} {
		t.Run("RH-31_no_run_starts_on_a_host_in_state_"+string(state), func(t *testing.T) {
			h := farHarness(t, state)
			h.addTask(ownerTask("a1"))
			h.quiet()
			h.quiet()
			if d := cmp.Diff([]string{"host " + hostFar + " " + string(state)}, h.hostWaits("a1")); d != "" {
				t.Errorf("queue_waiting of kind host (-want +got):\n%s", d)
			}
			if n := len(h.rt.starts()); n != 0 {
				t.Errorf("starts = %d, want none", n)
			}
			h.setFar(model.HostUp)
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			if got := h.run(RunID("a1", 1)).Worker.Host; got != hostFar {
				t.Errorf("worker host = %q, want %q", got, hostFar)
			}
		})
	}
	t.Run("RH-31_a_waiting_task_raises_no_stalled_loop", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		h := newHarness(t, cfg)
		h.far = &fakeHosts{state: model.HostUnreachable}
		h.withOwner()
		h.start()
		h.addTask(ownerTask("a1"))
		h.quiet()
		h.advance(3 * stallLimit)
		if len(h.hostWaits("a1")) == 0 {
			t.Error("no queue_waiting of kind host: the task did not wait for the host")
		}
		if qs := h.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions = %v, want none: the wait ends by itself", qs)
		}
	})
	t.Run("RH-31_a_host_that_goes_down_during_the_pick_starts_nothing", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		h.pk.during = func() {
			h.far.mu.Lock()
			defer h.far.mu.Unlock()
			h.far.state = model.HostTunnelDown
		}
		h.addTask(model.Task{ID: "a1", Title: "pick me", Prompt: promptA1})
		h.until(func() bool { return strings.Contains(h.logs.String(), "the picked task waits for the host") })
		h.quiet()
		if n := len(h.rt.starts()); n != 0 || h.task("a1").State != model.TaskQueued {
			t.Errorf("starts = %d, task %s, want none and queued", n, h.task("a1").State)
		}
	})
	t.Run("RH-31_a_host_nobody_probes_is_unreachable", func(t *testing.T) {
		for _, d := range []*Deps{{}, {Hosts: &fakeHosts{state: model.HostUp}}} {
			if got, want := d.hostHold(config.Project{Host: otherCase}), "host other unreachable"; got != want {
				t.Errorf("hostHold = %q, want %q", got, want)
			}
			if got := d.hostHold(config.Project{Host: config.HostLocal}); got != "" {
				t.Errorf("hostHold(local) = %q, want none", got)
			}
		}
	})
}

func TestHostGateLiveRuns(t *testing.T) {
	parallel(t)
	t.Run("RH-31_a_live_run_is_unknown_not_stalled_and_resumes_with_a_fresh_window", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.setFar(model.HostUnreachable)
		if !h.unknown(run.ID) {
			t.Fatal("the watch of a run on an unreachable host is not unknown")
		}
		observed := len(h.rt.observes())
		h.advance(stallAfter)
		h.advance(stallAfter)
		if !strings.Contains(h.logs.String(), spareHost) {
			t.Error("no spared timer logged: the stall timer did not fire")
		}
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want working", got)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("sent = %q, want no nudge", got)
		}
		if n := len(h.rt.observes()); n != observed {
			t.Errorf("observes while down = %d, want %d", n, observed)
		}
		h.setFar(model.HostUp)
		if n := len(h.rt.observes()); n != observed+1 {
			t.Fatalf("observes after the host is up = %d, want %d", n, observed+1)
		}
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		if h.unknown(run.ID) {
			t.Error("the status stays unknown after the host is up")
		}
		h.advance(stallAfter - time.Minute)
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("sent within the fresh stall window = %q, want none", got)
		}
	})
	t.Run("RH-31_an_event_of_the_observation_before_the_host_went_down_is_dropped", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		var ran int
		var event func(context.Context)
		h.onLoop(func(ctx context.Context) {
			w := h.s.watched[run.ID]
			event = h.s.current(w, w.gen, func(context.Context) { ran++ })
			event(ctx)
		})
		if ran != 1 {
			t.Fatalf("events run while the host is up = %d, want 1", ran)
		}
		h.setFar(model.HostUnreachable)
		var counted int64
		h.onLoop(func(ctx context.Context) {
			before := h.s.applied.Load()
			event(ctx)
			counted = h.s.applied.Load() - before
		})
		if ran != 1 || counted != 0 {
			t.Errorf("events run = %d, counted as applied = %d, want 1 and 0: the stale event is dropped", ran, counted)
		}
	})
	t.Run("RH-31_an_event_read_before_the_loop_saw_the_host_go_down_is_not_judged", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		var parked, unknown bool
		h.onLoop(func(ctx context.Context) {
			h.far.mu.Lock()
			h.far.state = model.HostUnreachable
			h.far.mu.Unlock()
			w := h.s.watched[run.ID]
			h.s.onRunEvent(ctx, w, runtime.RunEvent{Type: runtime.RunEventStalled})
			parked, unknown = w.hostDown, w.unknown
		})
		if !parked || !unknown {
			t.Errorf("parked = %v, unknown = %v, want both", parked, unknown)
		}
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want working", got)
		}
	})
	t.Run("RH-31_the_worker_timeout_ends_no_run_on_a_down_host", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		h.setFar(model.HostTunnelDown)
		h.advance(workerTimeout)
		h.advance(workerMaxWall)
		if !strings.Contains(h.logs.String(), spareHost) {
			t.Error("no spared timer logged: no run timer fired")
		}
		if got := h.run(run.ID).State; got.Terminal() {
			t.Errorf("run state = %s, want it live", got)
		}
		if n := len(h.runs("a1")); n != 1 {
			t.Errorf("runs = %d, want 1", n)
		}
	})
	t.Run("RH-31_a_restart_while_the_host_is_down_observes_once_it_is_up", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		h.setFar(model.HostUnreachable)
		h.restart()
		h.quiet()
		if n := len(h.rt.observes()); n != 0 || !h.unknown(run.ID) {
			t.Fatalf("observes = %d, unknown = %v, want 0 and true", n, h.unknown(run.ID))
		}
		h.setFar(model.HostUp)
		if n := len(h.rt.observes()); n != 1 {
			t.Errorf("observes after the host is up = %d, want 1", n)
		}
	})
}

// heldSteps lists the details of id's host_held events.
func (h *harness) heldSteps(id model.TaskID) []string {
	h.t.Helper()
	return h.events(id, model.EventHostHeld)
}

func TestHostGateHoldsSteps(t *testing.T) {
	parallel(t)
	nudge := func(h *harness, run model.Run) {
		h.t.Helper()
		h.onLoop(func(ctx context.Context) {
			if err := h.s.nudge(ctx, h.s.projects[0], run, prompt.NudgeStall, nil); err != nil {
				h.t.Errorf("nudge: %v", err)
			}
		})
	}
	t.Run("RH-31_a_nudge_waits_for_the_host_and_is_sent_once", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		h.setFar(model.HostTunnelDown)
		nudge(h, run)
		nudge(h, run)
		if d := cmp.Diff([]string{heldNudge + " waits: host far tunnel_down"}, h.heldSteps("a1")); d != "" {
			t.Errorf("host_held (-want +got):\n%s", d)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Fatalf("sent while down = %q, want none", got)
		}
		h.setFar(model.HostUp)
		if got := h.nudged(run.Worker.Agent, 1); !cmp.Equal(got, []string{nudgeText(t, prompt.NudgeStall)}) {
			t.Errorf("sent = %q, want the held nudge once", got)
		}
	})
	t.Run("RH-31_a_handover_starts_its_fresh_run_once_the_host_is_up", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		h.setFar(model.HostVersionMismatch)
		h.onLoop(func(ctx context.Context) {
			if err := h.s.handOver(ctx, h.s.projects[0], run, "spent", model.RolloverStall, model.TaskPaused); err != nil {
				t.Errorf("handOver: %v", err)
			}
		})
		if d := cmp.Diff([]string{"handover waits: host far version_mismatch"}, h.heldSteps("a1")); d != "" {
			t.Errorf("host_held (-want +got):\n%s", d)
		}
		if n := len(h.runs("a1")); n != 1 {
			t.Fatalf("runs while down = %d, want 1", n)
		}
		h.setFar(model.HostUp)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
	})
	t.Run("RH-31_the_step_of_a_run_that_ended_meanwhile_is_dropped", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		h.setFar(model.HostTunnelDown)
		nudge(h, run)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, run.ID, model.RunCanceled, "owner"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "owner")
		})
		h.setFar(model.HostUp)
		var owed int
		h.onLoop(func(context.Context) { owed = len(h.s.hostOwes) })
		if got := h.rt.sent(run.Worker.Agent); owed != 0 || len(got) != 0 {
			t.Errorf("owed = %d, sent = %q, want neither", owed, got)
		}
	})
	t.Run("RH-31_a_held_step_that_fails_stays_owed_and_runs_again", func(t *testing.T) {
		h := farHarness(t, model.HostUp)
		run := h.startOwner("a1")
		h.setFar(model.HostTunnelDown)
		var calls atomic.Int64
		h.onLoop(func(ctx context.Context) {
			held, err := h.s.holdForHost(ctx, h.s.projects[0], run, "step", func(context.Context, config.Project) error {
				if calls.Add(1) == 1 {
					return errStep
				}
				return nil
			})
			if err != nil || !held {
				t.Errorf("holdForHost = %v, %v, want held", held, err)
			}
		})
		h.moveHost(model.HostUp)
		h.until(func() bool { return calls.Load() == 1 })
		h.onLoop(func(context.Context) {
			if len(h.s.hostOwes) != 1 {
				t.Errorf("owed after the failure = %d, want 1", len(h.s.hostOwes))
			}
		})
		h.advance(RetryAfter)
		h.quiet()
		if got := calls.Load(); got != 2 {
			t.Errorf("step ran %d times, want 2: failed once, then again", got)
		}
	})
	t.Run("RH-31_an_unrecorded_hold_is_an_error", func(t *testing.T) {
		h := newHarness(t, testConfig())
		s := &Scheduler{d: Deps{Store: closedStore(t, h.clk), Hosts: &fakeHosts{state: model.HostTunnelDown}},
			hostOwes: map[model.RunID]hostOwed{}}
		held, err := s.holdForHost(t.Context(), config.Project{Host: hostFar}, model.Run{ID: "r1", TaskID: "a1"}, "step", nil)
		if err == nil || !held || len(s.hostOwes) != 0 {
			t.Errorf("holdForHost = %v, %v with %d owed, want held with an error and none owed", held, err, len(s.hostOwes))
		}
	})
}

// The host pass drops nothing of another host: a local run is never parked.
func TestHostGateSparesLocalRuns(t *testing.T) {
	parallel(t)
	t.Run("RH-31_a_local_run_ignores_the_health_of_other_hosts", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.onLoop(func(context.Context) { h.s.d.Hosts = &fakeHosts{state: model.HostUnreachable} })
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		if h.unknown(run.ID) || h.run(run.ID).State != model.RunWorking {
			t.Error("a local run is held by a remote host's health")
		}
	})
}
