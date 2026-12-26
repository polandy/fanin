package sched

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtail"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// tailOf reads the tail file in the run directory of id.
func (h *harness) tailOf(id model.RunID) string {
	h.t.Helper()
	got, err := runtail.Read(h.files.RunDir(id))
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

// writeTail puts tail into the run directory of id, as a pane event would.
func (h *harness) writeTail(id model.RunID, tail string) {
	h.t.Helper()
	if err := runtail.Write(h.files.RunDir(id), tail); err != nil {
		h.t.Fatal(err)
	}
}

// TestRunTailFile covers SCENARIOS SQ-41 and SQ-42 in the scheduler.
func TestRunTailFile(t *testing.T) {
	parallel(t)
	t.Run("SQ-41_keeping_a_pane_tail_writes_the_file_and_no_database_row", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.stop()
		var writes atomic.Int64
		h.storeOpts = append(h.storeOpts, store.WithWriteHook(func(int, string) error {
			writes.Add(1)
			return nil
		}))
		h.reopen()
		s, err := New(Deps{Config: h.cfg, Store: h.st, Runtime: h.rt, Picker: h.pk, Files: h.files, Clock: h.clk,
			Log: slog.New(slog.NewTextHandler(h.logs, nil))})
		if err != nil {
			t.Fatal(err)
		}
		s.keepTail(t.Context(), s.d.Log, run.ID, "⏺ working\nscreen line")
		if n := writes.Load(); n != 0 {
			t.Errorf("store writes = %d, want none", n)
		}
		if got := h.tailOf(run.ID); got != "⏺ working\nscreen line" {
			t.Errorf("tail file = %q", got)
		}
	})

	t.Run("SQ-42_an_unwritable_run_directory_logs_and_the_ladder_goes_on", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		dir := h.files.RunDir(run.ID)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle, Tail: "screen"})
		h.nudged(run.Worker.Agent, 1)
		h.until(h.logged(TailNotKept))
		if got := h.run(run.ID).State; got.Terminal() {
			t.Errorf("run = %s, want it live", got)
		}
	})
}

// TestHandoverReadsTheTailFile covers SCENARIOS RP-44.
func TestHandoverReadsTheTailFile(t *testing.T) {
	parallel(t)
	t.Run("RP-44_the_next_prompt_carries_the_last_lines_of_the_ended_runs_tail_file", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		lines := make([]string, 100)
		for i := range lines {
			lines[i] = fmt.Sprintf("pane-line-%03d", i+1)
		}
		h.writeTail(run.ID, strings.Join(lines, "\n"))
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		next := h.startSpec(AgentName("a1", 2)).Prompt
		if !strings.Contains(next, lines[99]) || !strings.Contains(next, lines[100-HandoverTailLines]) ||
			strings.Contains(next, lines[100-HandoverTailLines-1]) {
			t.Errorf("next prompt does not carry exactly the last %d tail lines:\n%s", HandoverTailLines, next)
		}
		if got := h.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("ended run = %s, want rolled_over", got)
		}
		if got := h.tailOf(run.ID); got != strings.Join(lines, "\n") {
			t.Errorf("tail file of the ended run has %d bytes, want it whole until the sweep", len(got))
		}
	})

	t.Run("RP-44_a_run_without_a_tail_file_hands_over_no_tail", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(got, prompt.NoTail) {
			t.Errorf("next prompt lacks %q:\n%s", prompt.NoTail, got)
		}
	})
}

// TestHandoverOfAnUnreadableTail covers SCENARIOS RP-44 and SQ-42.
func TestHandoverOfAnUnreadableTail(t *testing.T) {
	parallel(t)
	t.Run("RP-44_an_unreadable_tail_file_is_logged_and_hands_over_no_tail", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		if err := os.Mkdir(runtail.Path(h.files.RunDir(run.ID)), 0o700); err != nil {
			t.Fatal(err)
		}
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(got, prompt.NoTail) {
			t.Errorf("next prompt lacks %q:\n%s", prompt.NoTail, got)
		}
		h.until(h.logged(TailNotRead))
	})
}

// TestSweptTail covers SCENARIOS SW-20.
func TestSweptTail(t *testing.T) {
	parallel(t)
	t.Run("SW-20_a_terminal_task_leaves_no_tail_after_the_sweep", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle, Tail: "last screen"})
		h.nudged(run.Worker.Agent, 1)
		if got := h.tailOf(run.ID); got != "last screen" {
			t.Fatalf("tail file = %q, want the pane tail", got)
		}
		h.cancelled(run)
		h.reapAfter(RunDirRetain)
		if _, err := os.Stat(runtail.Path(h.files.RunDir(run.ID))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("tail file after the sweep: %v, want gone", err)
		}
	})
}
