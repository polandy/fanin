package sched

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
)

// fetchCmd is the git subcommand the network failure is judged on.
const fetchCmd = "fetch"

// prepFetchArgv is the fetch of the worktree preparation.
var prepFetchArgv = []string{gitBin, "-C", pathAlpha, fetchCmd, "--quiet", "origin", baseMain}

var errDNS = fmt.Errorf("prepare: %w", &runtime.ExitError{Argv: prepFetchArgv, Code: 128,
	StderrTail: "ssh: Could not resolve hostname github.com: Temporary failure in name resolution"})

var errAuth = fmt.Errorf("prepare: %w", &runtime.ExitError{Argv: prepFetchArgv, Code: 128,
	StderrTail: "git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository."})

// netConfig is testConfig with the network outage bound of the spawn retry.
func netConfig() config.Config {
	cfg := testConfig()
	cfg.Projects[0].Gate.NetworkOutage = config.Duration(2 * time.Hour)
	return cfg
}

// nextSpawnRetry moves the clock to the armed spawn_retry timer of a1.
func (h *harness) nextSpawnRetry() {
	h.t.Helper()
	var due time.Time
	h.until(func() bool {
		d, ok := h.timers("a1")[TimerSpawnRetry]
		due = d
		return ok && d.After(h.clk.Now())
	})
	h.advance(due.Sub(h.clk.Now()))
}

// see SCENARIOS SP-32
func TestSpawnNetworkRetry(t *testing.T) {
	parallel(t)
	t.Run("SP-32_a_dns_outage_retries_with_backoff_then_spawns_without_a_question", func(t *testing.T) {
		h := newHarness(t, netConfig())
		h.withOwner()
		h.wt.errs = []error{errDNS, errDNS, errDNS}
		h.start()
		h.addTask(ownerTask("a1"))
		var waits []time.Duration
		for range 3 {
			h.until(func() bool {
				_, ok := h.timers("a1")[TimerSpawnRetry]
				return ok && h.task("a1").State == model.TaskQueued
			})
			waits = append(waits, h.timers("a1")[TimerSpawnRetry].Sub(h.clk.Now()))
			h.nextSpawnRetry()
		}
		h.until(h.runIn(RunID("a1", 4), model.RunWorking))
		if want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}; !slices.Equal(waits, want) {
			t.Errorf("backoff = %v, want %v", waits, want)
		}
		if n := h.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
		if n := len(h.rt.starts()); n != 1 {
			t.Errorf("starts = %d, want 1", n)
		}
		if got := h.events("a1", model.EventTaskState); slices.ContainsFunc(got, func(d string) bool { return strings.HasPrefix(d, SpawnFailedDetail) }) {
			t.Errorf("task states = %q, want no spawn failure", got)
		}
	})

	t.Run("SP-32_a_dispatch_pass_during_the_backoff_leaves_the_task_queued", func(t *testing.T) {
		h := newHarness(t, netConfig())
		h.wt.errs = []error{errDNS}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(func() bool {
			_, ok := h.timers("a1")[TimerSpawnRetry]
			return ok && h.task("a1").State == model.TaskQueued
		})
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if got := h.task("a1").State; got != model.TaskQueued {
			t.Errorf("a1 = %s, want %s while its spawn_retry timer is armed", got, model.TaskQueued)
		}
	})

	t.Run("SP-32_an_outage_past_the_bound_asks_once_with_resume_recommended", func(t *testing.T) {
		h := newHarness(t, netConfig())
		h.withOwner()
		h.wt.err = errDNS
		h.start()
		h.addTask(ownerTask("a1"))
		began := h.clk.Now()
		for range 100 {
			h.until(func() bool {
				_, ok := h.timers("a1")[TimerSpawnRetry]
				return ok || h.task("a1").State == model.TaskFailed
			})
			if h.task("a1").State == model.TaskFailed {
				break
			}
			h.nextSpawnRetry()
		}
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.clk.Now().Sub(began); got != 2*time.Hour {
			t.Errorf("failed %s into the outage, want at the 2h bound", got)
		}
		q := h.stuckQuestion("a1")
		if got := q.Options[q.Recommended].Label; got != owner.StuckResume {
			t.Errorf("recommended %q, want %q", got, owner.StuckResume)
		}
		h.advance(2 * time.Hour)
		if n := h.questionsOf("a1"); n != 1 {
			t.Errorf("open questions = %d, want exactly one", n)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})

	t.Run("SP-32_an_auth_error_still_fails_at_once", func(t *testing.T) {
		h := newHarness(t, netConfig())
		h.wt.errs = []error{errAuth}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if _, ok := h.timers("a1")[TimerSpawnRetry]; ok {
			t.Errorf("a spawn_retry timer is armed, want none after an auth error")
		}
		if n := len(h.runs("a1")); n != 1 {
			t.Errorf("runs = %d, want 1", n)
		}
	})
}
