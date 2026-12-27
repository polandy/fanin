package hc_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var cfg = hc.DefaultConfig()

const (
	trustScreen = "Do you trust the files in this folder?\n\n Quick safety check: Is this a project you created or one you trust this folder?\n ❯ 1. Yes, I trust this folder\n   2. No, exit\n"
	emptyBox    = "╭────╮\n❯ \n"
	typedBox    = "╭────╮\n❯ do the task\n"
)

// ready answers the stream open and the ReadyWindow wait of a Start after `hc run`.
func (f *fixture) ready(t *testing.T) *stream {
	t.Helper()
	s := f.open(t)
	f.wait(t, cfg.ReadyWindow)
	return s
}

// TestStartRefusesBadSpecs covers a spec refused before any hc call (see SCENARIOS HC-1).
func TestStartRefusesBadSpecs(t *testing.T) {
	opencode := spec
	opencode.Kind = runtime.KindOpencode
	badName := spec
	badName.Agent = "Proj 3"
	noMCP := spec
	noMCP.MCPConfig = ""
	for name, s := range map[string]runtime.RunSpec{
		"HC-1_opencode_kind": opencode, "HC-1_bad_agent_name": badName, "HC-1_no_mcp_config": noMCP,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			res := <-f.startAsync(s)
			if !errors.Is(res.err, runtime.ErrInvalidSpec) {
				t.Errorf("Start = %v, want ErrInvalidSpec", res.err)
			}
			if calls := f.runner.Calls(); len(calls) != 0 {
				t.Errorf("hc calls = %v, want none", calls)
			}
		})
	}
}

// see SCENARIOS VF-19: a run with a skill dir hands it to claude as --add-dir.
func TestStartSkillDir(t *testing.T) {
	f := newFixture(t)
	s := spec
	s.SkillDir = "/wt-skills"
	n := len(runArgv) - 3
	argv := append(append(append([]string(nil), runArgv[:n]...), "--add-dir", s.SkillDir), runArgv[n:]...)
	f.runner.Expect(argv, testutil.Reply{Stdout: runAnswer})
	done := f.startAsync(s)
	l := f.ready(t)
	l.lines <- snapshot(1, "live", "")
	l.lines <- heartbeat(1)
	l.lines <- statusLine(2, root("working"), noRecords)
	if res := <-done; res.err != nil {
		t.Fatalf("Start: %v", res.err)
	}
}

func TestStartReady(t *testing.T) {
	for _, state := range []string{"working", "blocked"} {
		t.Run("HC-3_first_root_"+state+"_ends_start", func(t *testing.T) {
			f := newFixture(t)
			f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
			done := f.startAsync(spec)
			s := f.ready(t)
			s.lines <- snapshot(1, "live", "")
			s.lines <- heartbeat(1)
			s.lines <- statusLine(2, root(state), noRecords)
			res := <-done
			if res.err != nil {
				t.Fatalf("Start: %v", res.err)
			}
			if diff := cmp.Diff(want, res.handle); diff != "" {
				t.Errorf("handle (-want +got):\n%s", diff)
			}
			f.runner.Done()
		})
	}
	t.Run("HC-3_remote_host_runs_on_it_and_keeps_the_address", func(t *testing.T) {
		f := newFixture(t)
		remote := spec
		remote.Host = remoteHost
		argv := append(hcv("run", "--bg", "--json", "--no-parent", "--no-notify", "--on", remoteHost), runArgv[6:]...)
		f.runner.Expect(argv, testutil.Reply{Stdout: `{"address":"host-a/t7","state":"live"}`})
		done := f.startAsync(remote)
		s := <-f.streamer.opens
		if got := strings.Join(s.cmd.Argv, " "); got != "hc events --json --terminal host-a/t7" {
			t.Errorf("stream argv = %q", got)
		}
		s.answer <- nil
		f.wait(t, cfg.ReadyWindow)
		s.lines <- snapshot(1, "live", workingRun)
		res := <-done
		if res.err != nil || res.handle.Pane != "host-a/t7" || res.handle.Host != remoteHost {
			t.Errorf("Start = %+v, %v; want pane host-a/t7 on %s", res.handle, res.err, remoteHost)
		}
		f.runner.Done()
	})
	t.Run("SP-6_idle_with_an_empty_box_gets_the_prompt_again", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: emptyBox})
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: `{"started":true,"status":"working","turn":2}`})
		f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: typedBox})
		f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterWorking})
		done := f.startAsync(spec)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", root("idle"))
		f.waitAndPass(t, cfg.WorkCheckInterval)
		f.wait(t, cfg.WorkCheckInterval)
		s.lines <- statusLine(2, workingRun, noRecords)
		if res := <-done; res.err != nil {
			t.Fatalf("Start: %v", res.err)
		}
		f.runner.Done()
	})
	t.Run("SP-6_idle_after_every_check_is_not_working_and_stops", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		for range cfg.WorkChecks {
			f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: typedBox})
			f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterIdle})
		}
		f.stopScript()
		done := f.startAsync(spec)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", root("idle"))
		for range cfg.WorkChecks {
			f.waitAndPass(t, cfg.WorkCheckInterval)
		}
		res := <-done
		if !errors.Is(res.err, runtime.ErrNotWorking) {
			t.Fatalf("Start = %v, want ErrNotWorking", res.err)
		}
		f.runner.Done()
	})
	t.Run("SP-6_failed_screen_read_is_an_error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		f.runner.Expect(readArgv(hc.InputLines), hcErr("unavailable", 1))
		f.stopScript()
		done := f.startAsync(spec)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", root("idle"))
		if res := <-done; res.err == nil {
			t.Fatal("Start = nil, want the read error")
		}
		f.runner.Done()
	})
}

// stopScript scripts the Stop of a failed start: get with the run's label, kill, rm.
func (f *fixture) stopScript() {
	f.runner.Expect(hcv("get", "--json", addr), testutil.Reply{Stdout: getAnswer("live")})
	f.runner.Expect(killArgv, testutil.Reply{Stdout: `{}`})
	f.runner.Expect(rmArgv, testutil.Reply{Stdout: removed})
}

func getAnswer(state string) string {
	return `{"address":"t7","state":"` + state + `","labels":{"fanin.run":"` + runID + `"}}`
}

func TestStartFailures(t *testing.T) {
	t.Run("HC-2_answer_without_address_is_odd_and_prompts_nothing", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: `{"state":"live"}`})
		res := <-f.startAsync(spec)
		if !errors.Is(res.err, runtime.ErrOddAnswer) {
			t.Errorf("Start = %v, want ErrOddAnswer", res.err)
		}
		f.runner.Done()
	})
	t.Run("HC-4_terminal_finished_before_a_report", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		f.runner.Expect(readArgv(hc.TrustDialogLines), testutil.Reply{Stdout: "claude: command not found\n"})
		f.runner.Expect(hcv("get", "--json", addr), testutil.Reply{Stdout: getAnswer("finished")})
		f.runner.Expect(rmArgv, testutil.Reply{Stdout: removed})
		done := f.startAsync(spec)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", "")
		s.lines <- eventLine(2, "finished", `{"exit_code":127}`)
		res := <-done
		if !errors.Is(res.err, runtime.ErrStartFailed) {
			t.Fatalf("Start = %v, want ErrStartFailed", res.err)
		}
		mustContain(t, res.err, "127", "command not found", addr)
		f.runner.Done()
	})
	t.Run("HC-4_run_answers_finished", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: `{"address":"t7","state":"finished","exit_code":2}`})
		f.runner.Expect(readArgv(hc.TrustDialogLines), testutil.Reply{Stdout: "bad flag\n"})
		f.runner.Expect(hcv("get", "--json", addr), testutil.Reply{Stdout: getAnswer("finished")})
		f.runner.Expect(rmArgv, testutil.Reply{Stdout: removed})
		res := <-f.startAsync(spec)
		if !errors.Is(res.err, runtime.ErrStartFailed) {
			t.Fatalf("Start = %v, want ErrStartFailed", res.err)
		}
		mustContain(t, res.err, "exit code 2", "bad flag")
		f.runner.Done()
	})
	t.Run("HC-5_no_report_and_trust_dialog_keeps_the_terminal", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		f.runner.Expect(readArgv(hc.TrustDialogLines), testutil.Reply{Stdout: trustScreen})
		done := f.startAsync(spec)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", "")
		f.clock.Advance(cfg.ReadyWindow)
		res := <-done
		if !errors.Is(res.err, runtime.ErrTrustDialog) {
			t.Fatalf("Start = %v, want ErrTrustDialog", res.err)
		}
		mustContain(t, res.err, addr, worktree)
		f.runner.Done()
	})
	t.Run("HC-5_no_report_and_no_dialog_is_start_failed", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		f.runner.Expect(readArgv(hc.TrustDialogLines), testutil.Reply{Stdout: "loading...\n"})
		f.stopScript()
		done := f.startAsync(spec)
		f.ready(t)
		f.clock.Advance(cfg.ReadyWindow)
		res := <-done
		if !errors.Is(res.err, runtime.ErrStartFailed) || errors.Is(res.err, runtime.ErrTrustDialog) {
			t.Fatalf("Start = %v, want ErrStartFailed only", res.err)
		}
		mustContain(t, res.err, "loading...")
		f.runner.Done()
	})
	t.Run("HC-6_failed_stop_is_named", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		f.runner.Expect(readArgv(hc.TrustDialogLines), testutil.Reply{Stdout: "loading...\n"})
		f.runner.Expect(hcv("get", "--json", addr), testutil.Reply{Stdout: getAnswer("live")})
		f.runner.Expect(killArgv, hcErr("unavailable", 1))
		done := f.startAsync(spec)
		f.ready(t)
		f.clock.Advance(cfg.ReadyWindow)
		res := <-done
		if !errors.Is(res.err, runtime.ErrStartFailed) {
			t.Fatalf("Start = %v, want ErrStartFailed", res.err)
		}
		mustContain(t, res.err, "stop it by hand", addr)
		f.runner.Done()
	})
	t.Run("HC-6_event_stream_refused_stops_the_terminal", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		f.stopScript()
		done := f.startAsync(spec)
		f.refuse(errors.New("no hc on PATH"))
		if res := <-done; !errors.Is(res.err, runtime.ErrStartFailed) {
			t.Fatalf("Start = %v, want ErrStartFailed", res.err)
		}
		f.runner.Done()
	})
}

func TestStartRun(t *testing.T) {
	t.Run("SP-2_unreachable_hc_is_retried_then_start_failed", func(t *testing.T) {
		f := newFixture(t)
		for range cfg.StartTries {
			f.runner.Expect(runArgv, hcErr("unavailable", 1))
		}
		done := f.startAsync(spec)
		for range cfg.StartTries - 1 {
			f.waitAndPass(t, cfg.StartInterval)
		}
		res := <-done
		if !errors.Is(res.err, runtime.ErrStartFailed) {
			t.Fatalf("Start = %v, want ErrStartFailed", res.err)
		}
		mustContain(t, res.err, "unavailable happened")
		var ee *runtime.ExitError
		if !errors.As(res.err, &ee) {
			t.Errorf("Start = %v, want the wrapped *runtime.ExitError", res.err)
		}
		f.runner.Done()
	})
	t.Run("SP-8_failed_spawn_keeps_the_stderr_tail_and_the_prompt_is_valid_UTF8", func(t *testing.T) {
		f := newFixture(t)
		long := spec
		long.Prompt = strings.Repeat("log ─ line\n", 400) + "cut \xe2\x94"
		argv := append(slices.Clone(runArgv[:len(runArgv)-1]), strings.ToValidUTF8(long.Prompt, ""))
		stderr := strings.Repeat("noise line before the cause\n", 200) + "invalid UTF-8 was detected"
		for range cfg.StartTries {
			f.runner.Expect(argv, testutil.Reply{ExitCode: 2, Stderr: stderr})
		}
		done := f.startAsync(long)
		for range cfg.StartTries - 1 {
			f.waitAndPass(t, cfg.StartInterval)
		}
		res := <-done
		if res.err == nil || !strings.HasSuffix(res.err.Error(), "invalid UTF-8 was detected") {
			t.Fatalf("Start error = %v, want it to end with hc's last stderr line", res.err)
		}
		f.runner.Done()
	})
	t.Run("HC-19_missing_hc_program_fails_at_once_with_the_path_hint", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Err: fmt.Errorf("run %q: %w", hc.Program, runtime.ErrProgramMissing)})
		res := <-f.startAsync(spec)
		if !errors.Is(res.err, runtime.ErrStartFailed) || !errors.Is(res.err, runtime.ErrProgramMissing) {
			t.Fatalf("Start = %v, want ErrStartFailed wrapping ErrProgramMissing", res.err)
		}
		mustContain(t, res.err, "PATH of the fanind service", "hc")
		f.runner.Done()
	})
	t.Run("SP-2_spawn_failed_then_started", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, hcErr("spawn_failed", 1))
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		done := f.startAsync(spec)
		f.waitAndPass(t, cfg.StartInterval)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", workingRun)
		if res := <-done; res.err != nil {
			t.Fatalf("Start: %v", res.err)
		}
		f.runner.Done()
	})
	for kind, part := range map[string]string{
		"invalid_params": "invalid_params", "config": "config", "machine_unknown": "hc machine add",
	} {
		t.Run("SP-15_"+kind+"_is_invalid_spec_at_once", func(t *testing.T) {
			f := newFixture(t)
			f.runner.Expect(runArgv, hcErr(kind, 2))
			res := <-f.startAsync(spec)
			if !errors.Is(res.err, runtime.ErrInvalidSpec) {
				t.Fatalf("Start = %v, want ErrInvalidSpec", res.err)
			}
			mustContain(t, res.err, part)
			f.runner.Done()
		})
	}
	t.Run("SP-3_name_taken_by_its_own_run_is_adopted", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, hcErr("name_taken", 1))
		f.runner.Expect(hcv("get", "--json", agent), testutil.Reply{Stdout: getAnswer("live")})
		done := f.startAsync(spec)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", workingRun)
		res := <-done
		if res.err != nil || res.handle.Pane != addr {
			t.Fatalf("Start = %+v, %v; want the adopted terminal %s", res.handle, res.err, addr)
		}
		f.runner.Done()
	})
	t.Run("SP-3_name_taken_by_another_is_agent_taken", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, hcErr("name_taken", 1))
		f.runner.Expect(hcv("get", "--json", agent),
			testutil.Reply{Stdout: `{"address":"t2","state":"live","labels":{"fanin.run":"T-9-run-1"}}`})
		res := <-f.startAsync(spec)
		if !errors.Is(res.err, runtime.ErrAgentTaken) {
			t.Fatalf("Start = %v, want ErrAgentTaken", res.err)
		}
		mustContain(t, res.err, "t2")
		f.runner.Done()
	})
	t.Run("SP-3_name_taken_and_unreadable_get_is_an_error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, hcErr("name_taken", 1))
		f.runner.Expect(hcv("get", "--json", agent), hcErr("unavailable", 1))
		res := <-f.startAsync(spec)
		if !errors.Is(res.err, runtime.ErrStatusUnknown) {
			t.Fatalf("Start = %v, want ErrStatusUnknown", res.err)
		}
		f.runner.Done()
	})
	t.Run("SP-1_path_dir_wraps_the_launch", func(t *testing.T) {
		f := newFixture(t)
		withPath := spec
		withPath.PathDir = "/path/to/shims"
		argv := append(append(append([]string{}, runArgv[:len(runArgv)-len(launch)]...),
			"sh", "-c", `PATH="$0:$PATH" exec "$@"`, "/path/to/shims"), launch...)
		f.runner.Expect(argv, testutil.Reply{Stdout: runAnswer})
		done := f.startAsync(withPath)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", workingRun)
		if res := <-done; res.err != nil {
			t.Fatalf("Start: %v", res.err)
		}
		f.runner.Done()
	})
}

// see SCENARIOS SP-39
func TestStartTempDir(t *testing.T) {
	f := newFixture(t)
	s := spec
	s.TempDir, s.PathDir = "/srv/tmp/fanin-run-1000/a1-run-1", "/path/to/shims"
	argv := append(append(append([]string{}, runArgv[:len(runArgv)-len(launch)]...),
		"env", "TMPDIR="+s.TempDir, "CLAUDE_CODE_TMPDIR="+s.TempDir,
		"sh", "-c", `PATH="$0:$PATH" exec "$@"`, "/path/to/shims"), launch...)
	f.runner.Expect(argv, testutil.Reply{Stdout: runAnswer})
	done := f.startAsync(s)
	l := f.ready(t)
	l.lines <- snapshot(1, "live", workingRun)
	if res := <-done; res.err != nil {
		t.Fatalf("Start: %v", res.err)
	}
	f.runner.Done()
}

// see SCENARIOS PM-17: claude gets the run's permission mode; a spec without one runs auto, as before.
func TestStartPermissionModePM17(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode model.PermissionMode
		want string
	}{
		{"PM-17_no_mode_is_auto", "", string(model.PermissionAuto)},
		{"PM-17_auto", model.PermissionAuto, string(model.PermissionAuto)},
		{"PM-17_dontAsk", model.PermissionDontAsk, string(model.PermissionDontAsk)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			s := spec
			s.PermissionMode = tc.mode
			argv := slices.Clone(runArgv)
			argv[slices.Index(argv, "--permission-mode")+1] = tc.want
			f.runner.Expect(argv, testutil.Reply{Stdout: runAnswer})
			done := f.startAsync(s)
			l := f.ready(t)
			l.lines <- snapshot(1, "live", "")
			l.lines <- heartbeat(1)
			l.lines <- statusLine(2, root("working"), noRecords)
			if res := <-done; res.err != nil {
				t.Fatalf("Start: %v", res.err)
			}
		})
	}
}
