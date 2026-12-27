package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// heldGates holds the first PR read until release closes or its ctx ends; every read answers from forge.
type heldGates struct {
	forge   *fakeForge
	in      chan struct{}
	release chan struct{}
	once    sync.Once
}

func newHeldGates(prs ...forge.PR) *heldGates {
	return &heldGates{forge: &fakeForge{prs: prs}, in: make(chan struct{}, 1), release: make(chan struct{})}
}

func (g *heldGates) For(_ context.Context, _ config.Project, pr int) (gate.Reader, gate.Target, error) {
	return &heldReader{g: g}, gate.Target{Kind: forge.KindGitHub, Repo: repoAlpha, Number: pr, Base: baseMain}, nil
}

type heldReader struct{ g *heldGates }

func (r *heldReader) PR(ctx context.Context, repo string, number int) (forge.PR, error) {
	r.g.once.Do(func() {
		r.g.in <- struct{}{}
		select {
		case <-r.g.release:
		case <-ctx.Done():
		}
	})
	return r.g.forge.PR(ctx, repo, number)
}

func (r *heldReader) Files(ctx context.Context, repo string, number int) ([]string, error) {
	return r.g.forge.Files(ctx, repo, number)
}

func (r *heldReader) Patches(ctx context.Context, repo string, number int) ([]forge.FilePatch, error) {
	return r.g.forge.Patches(ctx, repo, number)
}

// onLoopUntil lets the loop step until cond, read on the loop goroutine, holds.
func (h *harness) onLoopUntil(cond func() bool) {
	h.t.Helper()
	h.until(func() bool {
		var ok bool
		h.onLoop(func(context.Context) { h.look = func() { ok = cond() } })
		return ok
	})
}

// alpha is the scheduler's config of project alpha; call it on the loop.
func (h *harness) alpha() config.Project {
	p, ok := h.s.project(projAlpha)
	if !ok {
		h.t.Errorf("project %s is not scheduled", projAlpha)
	}
	return p
}

// renamed moves table aside until the returned restore runs, so every read of it fails.
func (h *harness) renamed(table string) (restore func()) {
	h.t.Helper()
	h.sql(fmt.Sprintf(`ALTER TABLE %s RENAME TO %s_aside`, table, table))
	return func() { h.sql(fmt.Sprintf(`ALTER TABLE %s_aside RENAME TO %s`, table, table)) }
}

func TestUnreadableStoreOnTheLoop(t *testing.T) {
	parallel(t)
	const eventsQuery = "FROM events e WHERE e.seq IN ("
	for _, c := range []struct {
		name, match string
		skip        int
		want        string
	}{
		{"open_tasks", "FROM tasks WHERE state NOT IN", 0, readOpenTasks},
		{"runs", "FROM runs WHERE task_id IN (", 0, "read the runs of 1 tasks"},
		{"armed_timers", "FROM timers", 0, readArmed},
		{"leases", "FROM leases", 0, "read the leases"},
		{"open_questions", "FROM owner_questions", 0, "read the open questions"},
		{"undriven_events", eventsQuery, 0, "read the undriven events"},
		{"driven_events", eventsQuery, 1, "read the driven events"},
	} {
		t.Run("WD-8_a_failed_read_of_the_"+c.name+"_fails_the_reconcile_read", func(t *testing.T) {
			h, q := queryFaulted(t, testConfig())
			h.withOwner()
			h.start()
			h.startOwner("a1")
			err := h.failedOn(q, c.match, c.skip, func(ctx context.Context) error {
				h.s.undriven.loaded = false // the events are read once per start
				_, err := h.s.readProgress(ctx)
				return err
			})
			if !errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), "sched: reconcile: "+c.want) {
				t.Errorf("readProgress = %v, want the store fault under %q", err, c.want)
			}
		})
	}

	t.Run("WD-8_an_unreadable_task_counts_as_gone_and_fails_the_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		var gone bool
		h.onLoop(func(ctx context.Context) { gone = h.s.gone(ctx, "nope") })
		if !gone {
			t.Error("gone(unknown task) = false, want true")
		}
		if !h.logged(`err="sched: read task nope:`)() {
			t.Errorf("log lacks the read failure:\n%s", h.logs.String())
		}
	})

	t.Run("WD-8_an_unreadable_task_after_its_pick_spawns_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.onLoop(func(ctx context.Context) { h.s.picked(ctx, h.alpha(), "nope", 0, pick.Result{}, nil) })
		if !h.logged("sched: read task nope after its pick")() {
			t.Errorf("log lacks the read failure:\n%s", h.logs.String())
		}
		if got := h.rt.starts(); len(got) != 0 {
			t.Errorf("starts = %v, want none", got)
		}
	})

	t.Run("WD-8_an_unreadable_task_fails_the_gate_read", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.gateRead(ctx, h.alpha(), model.Run{TaskID: "nope"}, prNumber, nil)
		})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("gateRead = %v, want %v", err, store.ErrNotFound)
		}
	})

	t.Run("WD-8_an_unwritable_started_worker_is_a_failed_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.rt.block = true
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunStarting))
		run := h.run(RunID("a1", 1))
		h.sql(`CREATE TRIGGER fault_run_state BEFORE UPDATE OF state ON runs BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		h.onLoop(func(ctx context.Context) {
			h.s.started(ctx, h.alpha(), run, runtime.RunHandle{Agent: "a1-late"}, nil)
		})
		h.sql(`DROP TRIGGER fault_run_state`)
		if !h.logged("cannot record the started worker")() {
			t.Errorf("log lacks the write failure:\n%s", h.logs.String())
		}
		if got := h.run(run.ID).State; got != model.RunStarting {
			t.Errorf("run state = %s, want %s", got, model.RunStarting)
		}
	})

	t.Run("WD-8_an_unknown_started_run_is_a_failed_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.onLoop(func(ctx context.Context) {
			h.s.started(ctx, h.alpha(), model.Run{ID: "nope", TaskID: "a1"}, runtime.RunHandle{Agent: "a1-late"}, nil)
		})
		if !h.logged("cannot record the started worker")() {
			t.Errorf("log lacks the read failure:\n%s", h.logs.String())
		}
	})

	t.Run("SP-18_an_unwritable_loop_state_drop_is_a_failed_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.start()
		h.startOwner("a1")
		h.onLoop(func(context.Context) { h.s.goAgain["a1"] = true })
		h.onLoopUntil(func() bool { _, ok := h.s.saved["a1"]; return ok })
		h.fault("task_loop", "DELETE")
		h.onLoop(func(context.Context) { delete(h.s.goAgain, "a1") })
		h.until(h.logged("sched: write the loop states"))
		h.clearFault("task_loop", "DELETE")
	})
}

func TestTimerOfAnEndedTask(t *testing.T) {
	parallel(t)
	t.Run("WD-8_a_timer_of_a_task_without_a_live_run_is_only_disarmed_and_a_gone_one_is_left_alone", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		task := ownerTask("b1")
		task.Project = projBash
		h.addTask(task)
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.fire(ctx, h.alpha(), store.Timer{ID: "ended-timer", Project: projBash, TaskID: "b1", Kind: TimerStall})
		})
		if err != nil {
			t.Errorf("fire = %v, want nil", err)
		}
		if got := h.timers("b1"); len(got) != 0 {
			t.Errorf("timers = %v, want none", got)
		}
	})
}

func TestLateResults(t *testing.T) {
	parallel(t)
	t.Run("OA-8_a_pick_that_returns_after_its_task_left_the_queue_spawns_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		before := len(h.rt.starts())
		h.onLoop(func(ctx context.Context) { h.s.picked(ctx, h.alpha(), "a1", 0, pick.Result{}, nil) })
		h.quiet()
		if got := len(h.rt.starts()); got != before {
			t.Errorf("starts = %d, want %d", got, before)
		}
	})

	t.Run("OA-8_a_gate_read_that_returns_after_its_task_ended_records_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		g := newHeldGates(greenPR())
		h.gates = g
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.await(g.in)
		h.sql(`UPDATE tasks SET state = 'done' WHERE id = 'a1'`)
		close(g.release)
		h.onLoopUntil(func() bool { _, busy := h.s.busy["a1"]; return !busy })
		if v := h.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdicts = %q, want none for an ended task", v)
		}
	})

	t.Run("WD-9_a_gate_turn_asked_during_a_read_reads_again_once_it_ends", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		h := newHarness(t, cfg)
		g := newHeldGates(pendingPR())
		h.gates = g
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.await(g.in)
		run = h.run(run.ID)
		h.onLoop(func(ctx context.Context) {
			if err := h.s.gateTurn(ctx, h.alpha(), run, prNumber); err != nil {
				t.Errorf("gateTurn = %v, want nil", err)
			}
		})
		close(g.release)
		h.until(func() bool { return g.forge.prReads() >= 2 })
	})

	t.Run("WD-9_a_review_asked_while_one_runs_starts_none", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if _, err := h.st.TakeLease(t.Context(), store.LeaseRequest{Project: projAlpha, TaskID: "a1",
			Kind: model.LeaseReview, Term: LeaseSlack}); err != nil {
			t.Fatal(err)
		}
		before := len(h.timers("a1"))
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.review(ctx, h.alpha(), h.run(RunID("a1", 1)), prNumber, "head")
		})
		if err != nil {
			t.Errorf("review = %v, want nil", err)
		}
		if got := len(h.timers("a1")); got != before {
			t.Errorf("timers = %d, want %d: a held review arms no re-gate", got, before)
		}
	})
}

func TestUnreadableBeforeASpawn(t *testing.T) {
	parallel(t)
	t.Run("MG-8_an_unreadable_holds_table_fails_arming_the_ci_holds", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		restore := h.renamed("holds")
		var err error
		h.onLoop(func(ctx context.Context) { err = h.s.armCIHolds(ctx, projAlpha) })
		restore()
		if err == nil || !strings.Contains(err.Error(), "sched: read the holds of alpha") {
			t.Errorf("armCIHolds = %v, want a holds read error", err)
		}
	})

	t.Run("CH-8_an_unreadable_open_PR_list_after_a_pick_spawns_nothing", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel = 1
		h := newHarness(t, cfg)
		h.unchecked.Store(true)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		before := len(h.rt.starts())
		restore := h.renamed("runs")
		h.onLoop(func(ctx context.Context) { h.s.picked(ctx, h.alpha(), "a2", 0, pick.Result{}, nil) })
		restore()
		if !h.logged("sched: read the open PRs of alpha before a spawn")() {
			t.Errorf("log lacks the read failure:\n%s", h.logs.String())
		}
		if got := len(h.rt.starts()); got != before {
			t.Errorf("starts = %d, want %d", got, before)
		}
	})

	t.Run("CH-7_an_unreadable_holds_table_after_a_pick_spawns_nothing", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel = 1
		h := newHarness(t, cfg)
		h.unchecked.Store(true)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		before := len(h.rt.starts())
		restore := h.renamed("holds")
		h.onLoop(func(ctx context.Context) { h.s.picked(ctx, h.alpha(), "a2", 0, pick.Result{}, nil) })
		restore()
		if !h.logged("sched: read the holds of alpha before a spawn")() {
			t.Errorf("log lacks the read failure:\n%s", h.logs.String())
		}
		if got := len(h.rt.starts()); got != before {
			t.Errorf("starts = %d, want %d", got, before)
		}
	})

	t.Run("OA-13_an_unreadable_stuck_task_is_logged_and_asks_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		h.onLoop(func(ctx context.Context) { h.s.onStuck(ctx, "nope") })
		if !h.logged(stuckAskFailed)() {
			t.Errorf("log lacks %q:\n%s", stuckAskFailed, h.logs.String())
		}
		if got := h.openQuestions(); len(got) != 0 {
			t.Errorf("questions = %+v, want none", got)
		}
	})
}

func TestGateLeaseEnds(t *testing.T) {
	parallel(t)
	t.Run("WD-9_a_gate_read_whose_lease_cannot_end_is_a_failed_step_and_records_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		g := newHeldGates(greenPR())
		h.gates = g
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.await(g.in)
		h.faultLease("DELETE", model.LeaseGate)
		close(g.release)
		h.until(h.logged("sched: end the " + string(model.LeaseGate) + " lease of task a1"))
		h.clearLeaseFault("DELETE", model.LeaseGate)
		if v := h.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdicts = %q, want none from a read whose lease did not end", v)
		}
	})

	t.Run("WD-8_an_unwritable_gate_timer_disarm_fails_the_fire", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		tm := store.Timer{Project: projAlpha, TaskID: "a1", Kind: gate.TimerWait, DueAt: epoch.Add(workerMaxWall)}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			var err error
			tm.ID, err = tx.ArmTimer(ctx, tm)
			return err
		})
		h.fault("timers", "DELETE")
		var err error
		h.onLoop(func(ctx context.Context) { err = h.s.fire(ctx, h.alpha(), tm) })
		h.clearFault("timers", "DELETE")
		if err == nil || !strings.Contains(err.Error(), "injected fault") {
			t.Errorf("fire = %v, want the injected disarm fault", err)
		}
	})

	t.Run("MG-11_a_gate_timer_of_a_task_that_no_longer_gates_reads_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.fire(ctx, h.alpha(), store.Timer{ID: "gone", Project: projAlpha, TaskID: "a1", Kind: gate.TimerWait})
		})
		if err != nil {
			t.Errorf("fire = %v, want nil", err)
		}
		if v := h.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdicts = %q, want none for a working task", v)
		}
	})
}
