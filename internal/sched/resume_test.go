package sched

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

func TestResume(t *testing.T) {
	parallel(t)
	t.Run("SP-10_restart_observes_the_live_run_again_and_starts_no_second_worker", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.stop()
		all, err := h.st.ArmedTimers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error { return disarm(ctx, tx, all[:1]) })
		h.restart()
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts after the restart = %d, want none", n)
		}
		want := runtime.RunHandle{TaskID: "a1", RunID: run.ID, Project: projAlpha,
			Agent: AgentName("a1", 1), Workspace: "ws-" + projAlpha, Tab: "tab-a1-1", Pane: "pane-a1-1"}
		if diff := cmp.Diff([]runtime.RunHandle{want}, h.rt.observes()); diff != "" {
			t.Errorf("observed (-want +got):\n%s", diff)
		}
		if got := h.timers("a1"); len(got) != 2 {
			t.Errorf("timers after the restart = %v, want stall and timeout armed again", got)
		}
		h.send(run.Worker.Agent, idle())
		h.advance(workerTimeout)
		if got := h.run(run.ID).State; got != model.RunTimedOut {
			t.Errorf("resumed run after %v = %s, want timed_out", workerTimeout, got)
		}
		if runs := h.runs("a1"); len(runs) != 1 {
			t.Errorf("runs = %d, want one", len(runs))
		}
	})

	t.Run("SP-11_run_without_a_pane_keeps_its_slot_and_starts_nothing", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel = 1
		h := newHarness(t, cfg)
		h.addTask(ownerTask("a1"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "slot 1"); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, model.Run{ID: RunID("a1", 1), TaskID: "a1", Number: 1, Slot: 1,
				Worker: model.Worker{Agent: AgentName("a1", 1)}}); err != nil {
				return err
			}
			return tx.SetRunState(ctx, RunID("a1", 1), model.RunWorking, "")
		})
		h.addTask(ownerTask("a2"))
		h.start()
		h.quiet()
		if n, m := len(h.rt.starts()), len(h.rt.observes()); n+m != 0 {
			t.Errorf("starts %d observes %d, want none", n, m)
		}
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %v, want none while a1 holds the slot", runs)
		}
		if !strings.Contains(h.logs.String(), "status of a1-1 unknown, no second worker started") {
			t.Errorf("logs lack the unknown status line:\n%s", h.logs)
		}
	})

	t.Run("SP-11_unobservable_worker_is_never_ended", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.stop()
		h.restartWith(func(rt *fakeRuntime) { rt.observeErr = runtime.ErrStatusUnknown })
		h.advance(workerTimeout)
		h.alive(run)
		if !strings.Contains(h.logs.String(), "no second worker started") {
			t.Errorf("logs lack the unknown status line:\n%s", h.logs)
		}
	})

	t.Run("SP-10_ended_run_is_not_resumed", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.start()
		run := h.startOwner("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, run.ID, model.RunCanceled, "owner")
		})
		h.quiet()
		h.restart()
		if n := len(h.rt.observes()); n != 0 {
			t.Errorf("observes = %d, want none for an ended run", n)
		}
	})
}

// restartWith reopens the store of a stopped scheduler and starts a fresh one with a runtime set prepares.
func (h *harness) restartWith(set func(*fakeRuntime)) {
	h.t.Helper()
	h.reopen()
	set(h.rt)
	// The owner service reads the store, as fanind's does, so it moves to the new one.
	if _, ok := h.questions.(*owner.Service); ok {
		h.withOwner()
	}
	h.start()
}

// reopen closes the store of a stopped scheduler, opens it again and takes a fresh runtime.
func (h *harness) reopen() {
	h.t.Helper()
	h.closeRaw()
	if err := h.st.Close(); err != nil {
		h.t.Fatal(err)
	}
	st, err := store.Open(h.t.Context(), h.path, h.clk, append([]store.Option{store.WithoutSync()}, h.storeOpts...)...)
	if err != nil {
		h.t.Fatal(err)
	}
	h.st, h.rt = st, newFakeRuntime()
}

func TestRunFails(t *testing.T) {
	t.Run("RH-9_unwired_remote_host_is_refused", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Host = hostFar
		cfg.Hosts = map[string]config.Host{hostFar: {Name: hostFar, Address: rhFarAddr}}
		if _, err := New(Deps{Config: cfg}); !errors.Is(err, ErrRemoteHost) {
			t.Errorf("New = %v, want %v", err, ErrRemoteHost)
		}
	})

	t.Run("RH-9_wired_remote_host_is_scheduled", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Host = hostFar
		cfg.Hosts = map[string]config.Host{hostFar: {Name: hostFar, Address: rhFarAddr}}
		d := Deps{Config: cfg, RemoteHosts: map[string]bool{hostFar: true}}
		if _, err := New(d); errors.Is(err, ErrRemoteHost) || !errors.Is(err, ErrMissingDep) {
			t.Errorf("New = %v, want only the missing dependencies", err)
		}
	})

	t.Run("unreadable_store_is_an_error", func(t *testing.T) {
		clk := clock.NewManual(epoch)
		st := closedStore(t, clk)
		s, err := New(Deps{Config: testConfig(), Store: st, Runtime: newFakeRuntime(), Picker: &fakePicker{},
			Files: failingFiles{}, Clock: clk, Log: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Run(t.Context()); err == nil {
			t.Error("Run on a closed store = nil, want an error")
		}
	})
}

func readSettings(t *testing.T, path string) claudeSettings {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != filePerm {
		t.Errorf("settings mode = %v, want %v", info.Mode().Perm(), os.FileMode(filePerm))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret") {
		t.Errorf("AW-14: settings carry the run token, which sh would show in its argv: %s", data)
	}
	var s claudeSettings
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFilesPrepare(t *testing.T) {
	dir := t.TempDir()
	f := Files{Dir: dir, DaemonURL: testDaemonURL}
	run := model.Run{ID: "a1-run-1", Token: "secret"}
	paths, err := f.Prepare(t.Context(), config.Project{}, run, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := RunPaths{MCPConfig: filepath.Join(dir, "a1-run-1", MCPConfigName),
		Settings: filepath.Join(dir, "a1-run-1", SettingsName), OpencodeConfig: filepath.Join(dir, "a1-run-1", OpencodeConfigName)}
	if diff := cmp.Diff(want, paths); diff != "" {
		t.Errorf("paths (-want +got):\n%s", diff)
	}
	path := paths.MCPConfig
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != filePerm {
		t.Errorf("mode = %v, want %v", info.Mode().Perm(), os.FileMode(filePerm))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got faninmcp.MCPConfig
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	wantMCP := faninmcp.MCPConfig{Servers: map[string]faninmcp.MCPServer{MCPServerName: {Command: DefaultCommand,
		Args: []string{WorkerMCPArg},
		Env:  map[string]string{faninmcp.EnvURL: f.DaemonURL, faninmcp.EnvRunID: "a1-run-1", faninmcp.EnvRunToken: "secret"}}}}
	if diff := cmp.Diff(wantMCP, got); diff != "" {
		t.Errorf("MCP config (-want +got):\n%s", diff)
	}
	group := func(matcher string, signal faninmcp.HookEvent) hookGroup {
		timeout := HookTimeoutSec
		if signal == faninmcp.HookPermission {
			timeout = PermissionWait
		}
		return hookGroup{Matcher: matcher, Hooks: []hookCommand{{Type: HookType, Timeout: timeout,
			Command: "'fanin' " + WorkerHookArg + " " + string(signal) + " '" + paths.MCPConfig + "'"}}}
	}
	hook := func(signal faninmcp.HookEvent) []hookGroup { return []hookGroup{group("", signal)} }
	wantSettings := claudeSettings{StatusLine: statusLine{Type: StatusLineType,
		Command: "'fanin' " + WorkerUsageArg + " '" + paths.MCPConfig + "'"},
		Hooks: map[string][]hookGroup{"PreToolUse": {group("", faninmcp.HookTool),
			group(BashMatcher, faninmcp.HookGuard)}, "PostToolUse": hook(faninmcp.HookTool),
			"Stop": hook(faninmcp.HookStop), "SessionEnd": hook(faninmcp.HookEnd), "SessionStart": hook(faninmcp.HookStart),
			"PermissionRequest": hook(faninmcp.HookPermission)},
		Permissions: permissions{Allow: []string{}, Deny: deniedClaude}, Env: map[string]string{EnvMCPIdle: "0"}}
	if diff := cmp.Diff(wantSettings, readSettings(t, paths.Settings)); diff != "" {
		t.Errorf("AW-14: settings (-want +got):\n%s", diff)
	}
	quoted, err := Files{Dir: t.TempDir(), DaemonURL: "http://h", Command: "/opt/it's/fanin"}.Prepare(t.Context(),
		config.Project{}, run, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := readSettings(t, quoted.Settings).StatusLine.Command,
		`'/opt/it'\''s/fanin' `+WorkerUsageArg+" '"+quoted.MCPConfig+"'"; got != want {
		t.Errorf("AW-14: command = %s, want %s", got, want)
	}

	blocked := filepath.Join(dir, "file")
	if err := os.WriteFile(blocked, nil, filePerm); err != nil {
		t.Fatal(err)
	}
	if _, err := (Files{Dir: blocked}).Prepare(t.Context(), config.Project{}, run, nil); err == nil {
		t.Error("Prepare under a file = nil, want an error")
	}
}

func TestFilesPrepareRolloverPct(t *testing.T) {
	t.Run("OB-8_the_run_env_carries_the_projects_rollover_pct", func(t *testing.T) {
		var p config.Project
		p.Budgets.RolloverPct = 60
		paths, err := Files{Dir: t.TempDir(), DaemonURL: "http://h"}.Prepare(t.Context(), p, model.Run{ID: "a2-run-1", Token: "tok"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		env, err := faninmcp.ReadRunEnv(paths.MCPConfig)
		if err != nil {
			t.Fatal(err)
		}
		if env.RolloverPct != 60 {
			t.Errorf("rollover pct = %d, want 60", env.RolloverPct)
		}
	})
}

// stuckStarting leaves task id running with a run in starting and no worker, as a restart in mid-spawn does.
func (h *harness) stuckStarting(id model.TaskID) {
	h.t.Helper()
	h.addTask(ownerTask(id))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, id, model.TaskRunning, "slot 1"); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: RunID(id, 1), TaskID: id, Number: 1, Slot: 1,
			Worker: model.Worker{Agent: AgentName(id, 1)}})
	})
}

func TestNeverStartedRun(t *testing.T) {
	parallel(t)
	t.Run("SP-20_a_run_in_starting_without_a_pane_after_a_restart_ends_and_the_task_spawns_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.stuckStarting("a1")
		h.start()
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		first := h.run(RunID("a1", 1))
		if first.State != model.RunFailed {
			t.Errorf("first run state = %s, want %s", first.State, model.RunFailed)
		}
		if got := strings.Join(h.events("a1", model.EventRunState), "\n"); !strings.Contains(got, NeverStartedDetail) {
			t.Errorf("run details = %q, want one with %q", got, NeverStartedDetail)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s again on its second run", got, model.TaskRunning)
		}
	})

	t.Run("SP-20_the_second_spawn_failing_fails_the_task_with_the_reason", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.stuckStarting("a1")
		h.rt.startErr = errPaneGone
		h.start()
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.events("a1", model.EventRunState); !strings.Contains(got[len(got)-1], SpawnFailedDetail) {
			t.Errorf("last run detail = %q, want %q in it", got[len(got)-1], SpawnFailedDetail)
		}
	})

	t.Run("SP-20_a_run_in_starting_with_a_stored_pane_is_observed_not_ended", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.stuckStarting("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunWorker(ctx, RunID("a1", 1), model.Worker{Agent: AgentName("a1", 1), Pane: "pane-a1-1"})
		})
		h.start()
		h.until(func() bool { return len(h.rt.observes()) == 1 })
		if got := h.run(RunID("a1", 1)).State; got != model.RunStarting {
			t.Errorf("run state = %s, want %s", got, model.RunStarting)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
}
