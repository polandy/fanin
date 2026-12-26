package sched

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
)

// fault makes every op (INSERT, UPDATE) on table abort, through a second connection to the store's file.
func (h *harness) fault(table, op string) {
	h.t.Helper()
	h.sql(fmt.Sprintf(`CREATE TRIGGER fault_%s_%s BEFORE %s ON %s BEGIN SELECT RAISE(ABORT, 'injected fault'); END`,
		table, op, op, table))
}

func (h *harness) clearFault(table, op string) {
	h.t.Helper()
	h.sql(fmt.Sprintf(`DROP TRIGGER fault_%s_%s`, table, op))
}

func (h *harness) sql(stmt string) {
	h.t.Helper()
	if err := h.exec(h.t.Context(), stmt); err != nil {
		h.t.Fatal(err)
	}
}

// sqlOnLoop runs stmt on the loop, so no step or progress check reads the store half-way through the change.
func (h *harness) sqlOnLoop(stmt string) {
	h.t.Helper()
	var err error
	h.onLoop(func(ctx context.Context) { err = h.exec(ctx, stmt) })
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) exec(ctx context.Context, stmt string) error {
	db, err := h.rawDB()
	if err != nil {
		return err
	}
	input := phaseInput.MatchString(stmt)
	if input {
		h.rawMu.Lock()
		defer h.rawMu.Unlock()
	}
	_, err = db.ExecContext(ctx, stmt)
	if err == nil && input {
		// The statement went past the store: derive the phases again, as its writes would (RP-47).
		if _, err = db.ExecContext(ctx, `UPDATE tasks SET phase = ''`); err == nil {
			_, err = h.st.BackfillPhases(ctx)
		}
	}
	if err == nil {
		err = h.touched(ctx)
	}
	return err
}

// rawDB is the one connection exec runs its statements on, beside the store's; closeRaw ends it.
func (h *harness) rawDB() (*sql.DB, error) {
	h.dbMu.Lock()
	defer h.dbMu.Unlock()
	if h.db == nil {
		db, err := sql.Open("sqlite", "file:"+h.path+"?_pragma=busy_timeout(5000)&_pragma=synchronous(OFF)")
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		h.db = db
	}
	return h.db, nil
}

func (h *harness) closeRaw() {
	h.t.Helper()
	h.dbMu.Lock()
	defer h.dbMu.Unlock()
	if h.db == nil {
		return
	}
	if err := h.db.Close(); err != nil {
		h.t.Error(err)
	}
	h.db = nil
}

// touched counts a store write that changes and signals nothing, so the loop keeps no task read from before it: the
// store does not count a statement of exec (SCENARIOS SQ-52).
func (h *harness) touched(ctx context.Context) error {
	return h.st.Quiet(ctx, func(context.Context, *store.Tx) error { return nil })
}

// phaseInput matches a statement that writes a row a task's phase is derived from.
var phaseInput = regexp.MustCompile(`(?is)\b(UPDATE|INSERT\s+INTO|DELETE\s+FROM|INSERT\s+OR\s+\w+\s+INTO)\s+(tasks|task_loop|leases)\b`)

func (h *harness) logged(line string) func() bool {
	return func() bool { return strings.Contains(h.logs.String(), line) }
}

const stepFailed = "step failed"

func TestStoreFaults(t *testing.T) {
	parallel(t)
	t.Run("WD-3_unwritable_timeout_never_ends_the_run_and_is_retried", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.fault("runs", "UPDATE")
		h.clk.Advance(workerTimeout)
		h.until(h.logged(stepFailed))
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Fatalf("run = %s, want working while the store refuses the write", got)
		}
		h.clearFault("runs", "UPDATE")
		h.clk.Advance(RetryAfter)
		h.until(h.runIn(run.ID, model.RunTimedOut))
	})

	t.Run("SP-11_unrecorded_start_leaves_the_status_unknown", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.fault("runs", "UPDATE")
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.logged("cannot record the started worker"))
		if got := h.run(RunID("a1", 1)).State; got != model.RunStarting {
			t.Errorf("run = %s, want starting", got)
		}
		if n := len(h.rt.observes()); n != 0 {
			t.Errorf("observes = %d, want none", n)
		}
	})

	t.Run("SP-8_unrecorded_failed_spawn_is_logged", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.startErr = runtime.ErrStartFailed
		h.fault("runs", "UPDATE")
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.logged("record the failed spawn"))
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
	})

	t.Run("unwritable_run_row_starts_no_worker", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.fault("runs", "INSERT")
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.logged(stepFailed))
		if got := h.task("a1").State; got != model.TaskQueued {
			t.Errorf("task = %s, want queued", got)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})

	t.Run("PK-3_unwritable_idle_end_keeps_the_task_queued", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Idle: true, Reason: textNoTodo}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		// Only the state: the pick's lease writes the task's phase (RP-47).
		h.sql(`CREATE TRIGGER fault_tasks_UPDATE BEFORE UPDATE OF state ON tasks BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		h.until(h.logged("end task a1"))
		if got := h.task("a1").State; got != model.TaskQueued {
			t.Errorf("task = %s, want queued", got)
		}
	})

	t.Run("PK-8_unwritable_events_keep_the_task_queued_and_start_no_worker", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Task: "x", Model: pick.ModelSonnet, Usage: headless.Usage{Input: 1}}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.fault("events", "INSERT")
		h.until(h.logged(stepFailed))
		if got := h.task("a1").State; got != model.TaskQueued {
			t.Errorf("task = %s, want queued", got)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})

	t.Run("unwritable_stall_move_is_a_failed_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.fault("runs", "UPDATE")
		n := h.s.applied.Load()
		h.rt.mu.Lock()
		feed := h.rt.feed(run.Worker.Agent)
		h.rt.mu.Unlock()
		h.feedEvent(feed, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallQuiet})
		h.until(func() bool { return h.s.applied.Load() > n && h.logged(stepFailed)() })
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working", got)
		}
	})

	t.Run("unwritable_result_keeps_the_timers", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.fault("timers", "DELETE")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, run.ID, model.Result{Kind: model.ResultNothing, Text: "none"})
		})
		h.until(h.logged("record the result"))
		if got := h.timers("a1"); len(got) != 2 {
			t.Errorf("timers = %v, want both still armed", got)
		}
	})

	t.Run("closed_store_is_a_failed_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		h.clk.Advance(stallAfter)
		h.until(h.logged(stepFailed))
		h.stop()
		st, err := store.Open(t.Context(), h.path, h.clk, store.WithoutSync())
		if err != nil {
			t.Fatal(err)
		}
		h.st = st
	})

	for _, op := range []string{"INSERT", "DELETE"} {
		t.Run("WD-1_unwritable_stall_timer_"+op+"_never_ends_the_run", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.start()
			run := h.startOwner("a1")
			h.send(run.Worker.Agent, idle())
			h.fault("timers", op)
			h.clk.Advance(stallAfter)
			h.until(h.logged(stepFailed))
			if got := h.run(run.ID).State; got != model.RunWorking {
				t.Errorf("run = %s, want working", got)
			}
		})
	}

	t.Run("SP-10_unwritable_timers_at_resume_stop_the_loop", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		h.stop()
		h.addTask(model.Task{ID: "b1", Project: projBash, Title: "bash"})
		all, err := h.st.ArmedTimers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error { return disarm(ctx, tx, all) })
		h.fault("timers", "INSERT")
		s, err := New(Deps{Config: h.cfg, Store: h.st, Runtime: newFakeRuntime(), Picker: h.pk, Files: h.files,
			Clock: h.clk, Log: slog.New(slog.NewTextHandler(h.logs, nil))})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "resume") {
			t.Errorf("Run = %v, want the resume error", err)
		}
	})
}
