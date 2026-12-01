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

// onLoopUntil lets the loop step until cond, read on the loop goroutine, holds.
func (h *harness) onLoopUntil(cond func() bool) {
	h.t.Helper()
	h.until(func() bool {
		var ok bool
		h.onLoop(func(context.Context) { ok = cond() })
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
	for _, table := range []string{"runs", "timers", "leases"} {
		t.Run("WD-8_an_unreadable_"+table+"_table_fails_the_reconcile_read", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.unchecked.Store(true)
			h.start()
			h.startOwner("a1")
			restore := h.renamed(table)
			var err error
			h.onLoop(func(ctx context.Context) { _, err = h.s.readProgress(ctx) })
			restore()
			if err == nil || !strings.Contains(err.Error(), "sched: reconcile: read the") {
				t.Errorf("readProgress = %v, want a reconcile read error", err)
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
	t.Run("WD-8_a_timer_of_a_task_without_a_live_run_is_only_disarmed_and_a_gone_one_is_left_alone", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		task := ownerTask("b1")
		task.Project = projBash
		h.addTask(task)
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.fire(ctx, h.alpha(), store.Timer{ID: "gone", Project: projBash, TaskID: "b1", Kind: TimerStall})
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
}
