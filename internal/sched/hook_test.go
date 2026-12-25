package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// quietIgnored is logged when a hooked run's quiet pane is not taken as a stall.
const quietIgnored = "quiet pane ignored"

// beat records a worker heartbeat: a tool-call beat is telemetry (OB-16), any other detail a progress event.
func (h *harness) beat(run model.Run, detail string) {
	h.t.Helper()
	if detail == model.ProgressHook {
		h.telemetry(run, model.TelemetryHookProgress)
		h.quiet()
		return
	}
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: run.TaskID,
			RunID: run.ID, Detail: detail})
		return err
	})
	h.quiet()
}

func TestHookHeartbeat(t *testing.T) {
	parallel(t)
	t.Run("AW-21_hooked_run_ignores_the_quiet_pane", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.beat(run, model.ProgressHook)
		h.send(run.Worker.Agent, quietStall("thinking"))
		if !strings.Contains(h.logs.String(), quietIgnored) {
			t.Fatalf("logs lack %q:\n%s", quietIgnored, h.logs)
		}
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Errorf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no stall nudge", got)
		}
	})

	t.Run("AW-21_heartbeats_keep_a_hooked_run_from_the_stall_timer", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.advance(stallAfter / 2)
		h.beat(run, model.ProgressHook)
		h.advance(stallAfter/2 + stallAfter/4)
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Fatalf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if due, ok := h.timers("a1")[TimerStall]; !ok || !due.After(h.clk.Now()) {
			t.Errorf("stall timer = %v (armed %t), want one after %v", due, ok, h.clk.Now())
		}
	})

	t.Run("AW-21_hooked_run_without_heartbeats_stalls_on_the_timer", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.beat(run, model.ProgressHook)
		h.advance(stallAfter)
		if got := h.nudged(run.Worker.Agent, 1); len(got) != 1 || got[0] != nudgeText(t, prompt.NudgeStall) {
			t.Errorf("prompts = %q, want one stall nudge", got)
		}
	})

	t.Run("AW-22_refused_stop_counts_as_hooks", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.beat(run, model.ProgressStopRefused)
		h.send(run.Worker.Agent, quietStall("thinking"))
		if !strings.Contains(h.logs.String(), quietIgnored) {
			t.Errorf("logs lack %q:\n%s", quietIgnored, h.logs)
		}
	})

	t.Run("AW-23_run_without_hooks_stalls_on_the_quiet_pane", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.beat(run, "tests green")
		h.send(run.Worker.Agent, quietStall("make test\nhangs here"))
		if got := h.nudged(run.Worker.Agent, 1); len(got) != 1 || got[0] != nudgeText(t, prompt.NudgeStall) {
			t.Fatalf("prompts = %q, want one stall nudge", got)
		}
		if got := h.run(run.ID); got.State != model.RunStalled || got.Budget.Stalls != 1 {
			t.Errorf("run = %s with %d stalls, want stalled with 1", got.State, got.Budget.Stalls)
		}
		if strings.Contains(h.logs.String(), quietIgnored) {
			t.Errorf("logs carry %q for a run without hooks", quietIgnored)
		}
	})
}

// TestRunSettingsInstallHooks covers AW-21 and AW-22: each Claude hook runs fanin worker-hook with the run's MCP
// config, never with the token on the command line.
func TestRunSettingsInstallHooks(t *testing.T) {
	run := model.Run{ID: "h1-run-1", Token: testToken}
	paths, err := Files{Dir: t.TempDir(), DaemonURL: "http://127.0.0.1:9"}.Prepare(t.Context(), config.Project{}, run, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Hooks map[string][]struct {
			Matcher *string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	readJSONFile(t, paths.Settings, &got)
	want := map[string]faninmcp.HookEvent{"PreToolUse": faninmcp.HookTool, "PostToolUse": faninmcp.HookTool,
		"Stop": faninmcp.HookStop, "SessionEnd": faninmcp.HookEnd, "SessionStart": faninmcp.HookStart,
		"PermissionRequest": faninmcp.HookPermission}
	if len(got.Hooks) != len(want) {
		t.Errorf("hook events = %v, want %v", got.Hooks, want)
	}
	for event, signal := range want {
		groups := got.Hooks[event]
		if len(groups) == 0 || groups[0].Matcher != nil || len(groups[0].Hooks) != 1 {
			t.Errorf("%s = %+v, want one hook for every tool first", event, groups)
			continue
		}
		hk := groups[0].Hooks[0]
		cmd := "'fanin' worker-hook " + string(signal) + " '" + paths.MCPConfig + "'"
		timeout := HookTimeoutSec
		if signal == faninmcp.HookPermission {
			timeout = PermissionWait
		}
		if hk.Type != HookType || hk.Command != cmd || hk.Timeout != timeout {
			t.Errorf("%s hook = %+v, want %s %q timeout %d", event, hk, HookType, cmd, timeout)
		}
		if strings.Contains(hk.Command, string(run.Token)) {
			t.Errorf("%s hook carries the token: %q", event, hk.Command)
		}
	}
}

// TestGuardHookInstalled covers GD-1: PreToolUse also runs the guard on Bash, with the project's push timeout.
func TestGuardHookInstalled(t *testing.T) {
	run := model.Run{ID: "g1-run-1", Token: testToken}
	p := config.Project{PushVerifyTimeout: config.Duration(45 * time.Minute)}
	paths, err := Files{Dir: t.TempDir(), DaemonURL: "http://127.0.0.1:9"}.Prepare(t.Context(), p, run, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := readSettings(t, paths.Settings)
	groups := got.Hooks["PreToolUse"]
	if len(groups) != 2 || groups[1].Matcher != BashMatcher {
		t.Fatalf("PreToolUse = %+v, want the heartbeat and a Bash guard", groups)
	}
	hk := groups[1].Hooks[0]
	if want := "'fanin' worker-hook guard '" + paths.MCPConfig + "'"; hk.Command != want || hk.Timeout != 45*60 {
		t.Errorf("guard hook = %+v, want %q with timeout %d", hk, want, 45*60)
	}
}

// testToken is the run token of the settings tests.
const testToken = "run-secret"
