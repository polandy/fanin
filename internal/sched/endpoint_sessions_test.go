package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/triage"
)

const (
	kindTwin     = "local-twin"
	localServer  = "http://127.0.0.1:8080"
	twinServer   = "http://LOCALHOST:8080/"
	fullOneOfOne = "the endpoint of kind local-model has no free session (1 in use, limit 1)"
)

// addEndpoint adds kind on the local server url with cap sessions, 0 for unset.
func addEndpoint(cfg *config.Config, kind, url string, sessions int) {
	cfg.WorkerKinds[kind] = config.WorkerKind{Runtime: config.RuntimeHerdr, Models: []string{modelSonnet},
		DefaultModel: modelSonnet, Endpoint: &config.Endpoint{BaseURL: url, Host: config.HostLocal, MaxSessions: sessions}}
}

// sessionConfig is testConfig with alpha on an endpoint kind of cap sessions and free project slots.
func sessionConfig(sessions int) config.Config {
	cfg := testConfig()
	addEndpoint(&cfg, kindEndpoint, localServer, sessions)
	cfg.Projects[0].WorkerKind, cfg.Projects[0].MaxParallel = kindEndpoint, 4
	return cfg
}

// waitsFull waits until id's last wait is reason and checks that no run of it started.
func (h *harness) waitsFull(id model.TaskID, reason string) {
	h.t.Helper()
	h.until(func() bool { return slices.Contains(h.waitsOf(id, model.WaitHostFull), reason) })
	h.quiet()
	h.assertHeld(id)
}

// kindOfRun is the kind live run id started with, "" when it is not live.
func (h *harness) kindOfRun(id model.RunID) string {
	h.t.Helper()
	runs, err := h.st.LiveRuns(h.ctx())
	if err != nil {
		h.t.Fatal(err)
	}
	if i := slices.IndexFunc(runs, func(r store.LiveRun) bool { return r.Run == id }); i >= 0 {
		return runs[i].Kind
	}
	return ""
}

// see SCENARIOS LD-34.
func TestLD34AnEndpointTakesMaxSessionsRuns(t *testing.T) {
	parallel(t)
	t.Run("LD-34_cap_2_starts_two_of_three_and_the_third_after_a_stop", func(t *testing.T) {
		h := newHarness(t, sessionConfig(2))
		h.start()
		h.startOwner("a1")
		h.startOwner("a2")
		h.addTask(ownerTask("a3"))
		h.waitsFull("a3", "the endpoint of kind local-model has no free session (2 in use, limit 2)")
		if got := len(h.rt.starts()); got != 2 {
			t.Fatalf("spawn calls = %d, want 2", got)
		}
		h.cancelTask("a1")
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		if got := len(h.rt.starts()); got != 3 {
			t.Errorf("spawn calls = %d, want 3", got)
		}
	})
	t.Run("LD-34_unset_is_one", func(t *testing.T) {
		h := newHarness(t, sessionConfig(0))
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.waitsFull("a2", fullOneOfOne)
	})
	t.Run("LD-34_a_reported_run_keeps_its_session", func(t *testing.T) {
		h := newHarness(t, sessionConfig(1))
		h.start()
		run := h.startOwner("a1")
		h.onLoop(func(ctx context.Context) {
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunState(ctx, run.ID, model.RunReported, "")
			})
			why, err := h.s.kindFull(ctx, kindEndpoint, "")
			if err != nil || why.Text != fullOneOfOne {
				t.Errorf("kindFull = %+v, %v; want %q", why, err, fullOneOfOne)
			}
		})
	})
	t.Run("LD-34_a_full_endpoint_pulls_no_parked_fix", func(t *testing.T) {
		cfg := sessionConfig(1)
		p := &cfg.Projects[0]
		p.BacklogPull, p.MaxActivePRs, p.MaxParkedPRs = config.BacklogPullFixes, 9, 9
		h := newHarness(t, cfg)
		h.start()
		h.startOwner("a1")
		h.addTask(parkedFix("f1"))
		h.quiet()
		h.parkedStill("f1")
		h.cancelTask("a1")
		h.pulled("f1")
	})
	t.Run("LD-34_start_now_high_and_the_fix_lane_wait_too", func(t *testing.T) {
		h := newHarness(t, sessionConfig(1))
		h.start()
		h.startOwner("a1")
		high, lane := ownerTask("a3"), ownerTask("a4")
		high.Priority, lane.FixLane = model.PriorityHigh, true
		h.addTask(ownerTask("a2"))
		h.addTask(high)
		h.addTask(lane)
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskStartNow(ctx, "a2") })
		for _, id := range []model.TaskID{"a2", "a3", "a4"} {
			h.waitsFull(id, fullOneOfOne)
		}
	})
	t.Run("LD-34_a_run_row_without_a_kind_counts_by_its_project", func(t *testing.T) {
		h := newHarness(t, sessionConfig(1))
		h.start()
		h.startOwner("a1")
		h.onLoop(func(ctx context.Context) {
			if err := h.exec(ctx, `UPDATE runs SET worker_kind = ''`); err != nil {
				t.Error(err)
			}
			h.s.live = liveRunsAt{}
			if why, err := h.s.kindFull(ctx, kindEndpoint, ""); err != nil || why.Text != fullOneOfOne {
				t.Errorf("kindFull = %+v, %v; want %q", why, err, fullOneOfOne)
			}
		})
	})
	t.Run("LD-34_a_kind_without_an_endpoint_starts_beside_a_full_one", func(t *testing.T) {
		h := newHarness(t, sessionConfig(1))
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a0"))
		h.waitsFull("a0", fullOneOfOne)
		for _, id := range []model.TaskID{"a2", "a3"} {
			plain := ownerTask(id)
			plain.WorkerKind = kindCC
			h.addTask(plain)
			h.until(h.runIn(RunID(id, 1), model.RunWorking))
		}
	})
}

// see SCENARIOS LD-34: without an endpoint kind the sessions are not even read.
func TestLD34WithoutAnEndpointNothingIsCounted(t *testing.T) {
	parallel(t)
	h := newHarness(t, testConfig())
	h.start()
	h.startOwner("a1")
	h.startOwner("a2")
	h.onLoop(func(context.Context) {
		if h.s.live.read {
			t.Error("the live runs were counted for a config without an endpoint")
		}
	})
}

// see SCENARIOS LD-34: the count comes from the run rows, so neither a restart nor a changed project kind loses it.
func TestLD34ARestartKeepsTheCount(t *testing.T) {
	parallel(t)
	cfg := sessionConfig(2)
	h := newHarness(t, cfg)
	h.start()
	h.startOwner("a1")
	h.startOwner("a2")
	h.stop()
	h.cfg.Projects[0].WorkerKind = kindCC
	h.restartWith(func(*fakeRuntime) {})
	third := ownerTask("a3")
	third.WorkerKind = kindEndpoint
	h.addTask(third)
	h.waitsFull("a3", "the endpoint of kind local-model has no free session (2 in use, limit 2)")
	h.cancelTask("a2")
	h.until(h.runIn(RunID("a3", 1), model.RunWorking))
}

// see SCENARIOS LD-35: another project and another spelling of the URL share the server; each kind keeps its own cap.
func TestLD35TheCapHoldsAcrossProjectsAndKinds(t *testing.T) {
	parallel(t)
	cfg := sessionConfig(1)
	addEndpoint(&cfg, kindTwin, twinServer, 2)
	cfg.Projects[1].Loop, cfg.Projects[1].WorkerKind, cfg.Projects[1].MaxParallel = config.LoopFanin, kindTwin, 4
	cfg.Projects[1].UnknownStatusLimit = config.Duration(unknownLimit)
	h := newHarness(t, cfg)
	h.start()
	h.startOwner("a1")
	h.addTask(inProject(ownerTask("b1"), projBash))
	h.until(h.runIn(RunID("b1", 1), model.RunWorking))
	h.addTask(inProject(ownerTask("b2"), projBash))
	h.waitsFull("b2", "the endpoint of kind local-twin has no free session (2 in use, limit 2)")
	h.cancelTask("a1")
	h.until(h.runIn(RunID("b2", 1), model.RunWorking))
	h.addTask(ownerTask("a2"))
	h.waitsFull("a2", "the endpoint of kind local-model has no free session (2 in use, limit 1)")
}

// see SCENARIOS LD-37.
func TestLD37PickersHoldASession(t *testing.T) {
	parallel(t)
	t.Run("LD-37_a_picker_on_a_full_endpoint_waits_and_costs_no_pick", func(t *testing.T) {
		cfg := sessionConfig(1)
		cfg.Projects[0].WorkerKind, cfg.Picker.Kind = kindCC, kindEndpoint
		h := newHarness(t, cfg)
		h.start()
		busy := ownerTask("a1")
		busy.WorkerKind = kindEndpoint
		h.addTask(busy)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.addTask(pickTask("a2"))
		h.waitsFull("a2", fullOneOfOne)
		if got := h.pk.calls(); got != 0 {
			t.Fatalf("picks = %d, want none", got)
		}
		h.cancelTask("a1")
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})
	t.Run("LD-37_a_pick_and_its_run_hold_one_session", func(t *testing.T) {
		cfg := sessionConfig(1)
		cfg.Picker.Kind = kindEndpoint
		h := newHarness(t, cfg)
		picking, release := make(chan struct{}, 1), make(chan struct{})
		h.pk.during = func() { picking <- struct{}{}; <-release }
		h.start()
		h.addTask(pickTask("a1"))
		h.await(picking)
		h.addTask(ownerTask("a2"))
		h.onLoop(func(ctx context.Context) {
			if ok, err := h.s.placeable(ctx, h.s.projects[0], ownerTask("a2")); ok || err != nil {
				t.Errorf("placeable during the pick = %t, %v; want false", ok, err)
			}
		})
		close(release)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.waitsFull("a2", fullOneOfOne)
	})
	for _, answer := range []string{PlanApprove, PlanDrop} {
		t.Run("LD-37_a_planner_waits_but_a_plan_answered_"+answer+"_does_not", func(t *testing.T) {
			h := newHarness(t, sessionConfig(1))
			svc := h.withOwner()
			pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
			h.planner = pl
			h.start()
			h.startOwner("a1")
			h.addTask(planTask("p1"))
			h.waitsFull("p1", fullOneOfOne)
			if got := len(pl.requests()); got != 0 {
				t.Fatalf("planner runs = %d, want none", got)
			}
			h.cancelTask("a1")
			h.until(h.taskIn("p1", model.TaskNeedsOwner))
			h.startOwner("a2")
			h.answerPlan(svc, "p1", answer)
			h.until(func() bool { return h.task("p1").State.Terminal() })
		})
	}
	t.Run("LD-37_a_planner_holds_a_session", func(t *testing.T) {
		h := newHarness(t, sessionConfig(1))
		h.withOwner()
		planning, release := make(chan struct{}, 1), make(chan struct{})
		h.planner = &fakePlanner{res: []plan.Result{{Plan: testPlan("")}},
			during: func() { planning <- struct{}{}; <-release }}
		h.start()
		h.addTask(planTask("p1"))
		h.await(planning)
		h.onLoop(func(ctx context.Context) {
			if why, err := h.s.kindFull(ctx, kindEndpoint, ""); err != nil || why.Text != fullOneOfOne {
				t.Errorf("kindFull during the plan = %+v, %v; want %q", why, err, fullOneOfOne)
			}
		})
		close(release)
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
	})
}

// sessionTriage is a rig whose picker kind is an endpoint of cap 1; the task's own runs are on another kind.
func sessionTriage(t *testing.T, tr *fakeTriager) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	addEndpoint(&cfg, kindEndpoint, localServer, 1)
	cfg.Picker.Kind = kindEndpoint
	cfg.Projects[0].Budgets.FixRoundsPerRun, cfg.Projects[0].Budgets.MaxRunsPerTask = 4, 4
	cfg.Projects[0].ModelRules = config.ModelRules{Upgrade: modelOpus}
	r := prRig(t, cfg, redPR())
	r.triager = tr
	r.start()
	return r
}

// see SCENARIOS LD-37: a triage never waits, since the task it is for may hold the last session.
func TestLD37TriageHoldsASession(t *testing.T) {
	parallel(t)
	t.Run("LD-37_on_a_full_endpoint_it_counts_as_failed", func(t *testing.T) {
		tr := &fakeTriager{res: triage.Result{Class: triage.ClassBrief, Diagnosis: diagVague}}
		r := sessionTriage(t, tr)
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.redRound(run, 2)
		r.onLoop(func(context.Context) {
			r.s.picking["x1"] = reservation{project: projBash, slot: 9, kinds: []string{kindEndpoint}}
		})
		r.reportEdited(run)
		r.until(func() bool { return len(r.triageClasses("a1")) == 1 })
		if diff := cmp.Diff([]string{string(triage.ClassFailed)}, r.triageClasses("a1")); diff != "" || len(tr.requests()) != 0 {
			t.Errorf("%d triage calls, classes (-want +got):\n%s", len(tr.requests()), diff)
		}
	})
	t.Run("LD-37_a_running_one_is_counted", func(t *testing.T) {
		tr := &fakeTriager{res: triage.Result{Class: triage.ClassBrief, Diagnosis: diagVague},
			held: make(chan struct{}, 1), release: make(chan struct{})}
		r := sessionTriage(t, tr)
		r.twoRoundsThenRed()
		r.await(tr.held)
		r.onLoop(func(ctx context.Context) {
			if why, err := r.s.kindFull(ctx, kindEndpoint, ""); err != nil || why.Text != fullOneOfOne {
				t.Errorf("kindFull during the triage = %+v, %v; want %q", why, err, fullOneOfOne)
			}
		})
		close(tr.release)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
	})
}

// see SCENARIOS LD-36.
func TestLD36AHandoverAndTheCap(t *testing.T) {
	parallel(t)
	handOver := func(h *harness, run model.Run) {
		h.t.Helper()
		h.onLoop(func(ctx context.Context) {
			if err := h.s.handOver(ctx, h.s.projects[0], run, "spent", model.RolloverStall, model.TaskPaused); err != nil {
				h.t.Errorf("handOver: %v", err)
			}
		})
	}
	t.Run("LD-36_a_fresh_run_takes_the_session_of_the_spent_one", func(t *testing.T) {
		h := newHarness(t, sessionConfig(1))
		h.start()
		run := h.startOwner("a1")
		handOver(h, run)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.kindOfRun(RunID("a1", 2)); got != kindEndpoint {
			t.Errorf("kind of run 2 = %q, want %q", got, kindEndpoint)
		}
		h.addTask(ownerTask("a2"))
		h.waitsFull("a2", fullOneOfOne)
	})
	t.Run("LD-36_onto_a_full_endpoint_it_waits_with_the_spent_run_live", func(t *testing.T) {
		cfg := sessionConfig(1)
		cfg.Projects[0].WorkerKind = kindCC
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		busy := ownerTask("a2")
		busy.WorkerKind = kindEndpoint
		h.addTask(busy)
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.onLoop(func(context.Context) { h.s.projects[0].WorkerKind = kindEndpoint })
		handOver(h, run)
		h.quiet()
		if n, got := len(h.runs("a1")), h.run(run.ID).State; n != 1 || got != model.RunWorking {
			t.Fatalf("a1 has %d runs, the first %s; want the one live run", n, got)
		}
		h.cancelTask("a2")
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
	})
}

// see SCENARIOS LD-34 and QD-6: a full endpoint takes no quota fallback, and the task starts once its own quota is back.
func TestLD34AFullEndpointTakesNoQuotaFallback(t *testing.T) {
	parallel(t)
	cfg := usageConfig(config.QuotaCandidate{Kind: kindEndpoint, Model: modelSonnet})
	addEndpoint(&cfg, kindEndpoint, localServer, 1)
	h, u := usageHarness(t, cfg)
	now := h.clk.Now()
	week := now.Add(7 * 24 * time.Hour)
	u.set(kindCC, reading(90, now.Add(planReset), 10, week), nil)
	h.start()
	h.addTask(ownerTask("a1"))
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	if got := h.kindOfRun(RunID("a1", 1)); got != kindEndpoint {
		t.Fatalf("kind of a1's run = %q, want its fallback %q", got, kindEndpoint)
	}
	h.addTask(ownerTask("a2"))
	h.planned("a2", 1)
	h.quiet()
	h.assertHeld("a2")
	if got := h.events("a2", model.EventModelQuotaFallback); len(got) != 0 {
		t.Errorf("model_quota_fallback = %q, want none for a full endpoint", got)
	}
}

// see SCENARIOS LD-34: a count that cannot be read starts nothing.
func TestLD34AnUnreadableCountStartsNothing(t *testing.T) {
	parallel(t)
	h := newHarness(t, sessionConfig(2))
	h.withOwner()
	h.start()
	h.onLoop(func(ctx context.Context) {
		gone, cancel := context.WithCancel(ctx)
		cancel()
		p := h.s.projects[0]
		for name, ask := range map[string]func() error{
			"place":     func() error { _, err := h.s.kindFull(gone, kindEndpoint, ""); return err },
			"planner":   func() error { _, err := h.s.runsPlanner(gone, planTask("p1")); return err },
			"placeable": func() error { ok, err := h.s.placeable(gone, p, planTask("p1")); return startedWith(ok, err) },
		} {
			h.s.live = liveRunsAt{}
			if err := ask(); !errors.Is(err, context.Canceled) {
				t.Errorf("%s = %v, want the read error and no start", name, err)
			}
		}
		h.s.live = liveRunsAt{}
		if at, err := h.s.place(gone, p, ownerTask("a1")); at.Host != "" || err == nil {
			t.Errorf("place = %+v, %v; want no host and an error", at, err)
		}
	})
}

// startedWith is err, or an error of its own when ok says a start may go on.
func startedWith(ok bool, err error) error {
	if ok {
		return errors.New("the start may go on")
	}
	return err
}

// see SCENARIOS LD-34.
func TestLD34TheWaitNamesWhatEndsIt(t *testing.T) {
	at := Placement{Candidates: []Candidate{{Host: hostNext, Reason: PlaceReason{Kind: PlaceEndpointFull, Text: fullOneOfOne}}}}
	want := "waits: " + fullOneOfOne + ". It starts when one of them ends"
	for _, kept := range []string{"", hostNext} {
		if got := hostWaitText(at, kept); got != want {
			t.Errorf("hostWaitText(kept %q) = %q, want %q", kept, got, want)
		}
	}
	if !strings.Contains(placeWhy(at), fullOneOfOne) {
		t.Errorf("placeWhy = %q, want %q", placeWhy(at), fullOneOfOne)
	}
}
