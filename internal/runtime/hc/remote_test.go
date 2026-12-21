package hc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	remoteAddr    = remoteHost + "/t7"
	localRunsDir  = "/var/lib/fanin/runs"
	workingScreen = "working\n"
)

var remoteHandle = runtime.RunHandle{TaskID: taskID, RunID: runID, Project: project, Host: remoteHost, Agent: agent,
	Pane: remoteAddr, Runtime: runtime.RuntimeHC}

// remoteFixture is a recorded hc 0.1.22 answer by name (testdata/remote-0.1.22.json).
func remoteFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/remote-0.1.22.json")
	if err != nil {
		t.Fatalf("read the recorded hc answers: %v", err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatalf("decode the recorded hc answers: %v", err)
	}
	if all[name] == nil {
		t.Fatalf("no recorded hc answer %q", name)
	}
	return string(all[name])
}

// TestRH16RemoteArgv checks that every hc call of a remote run addresses <host>/<terminal> (RH-16).
func TestRH16RemoteArgv(t *testing.T) {
	ctx := context.Background()
	live := testutil.Reply{Stdout: remoteFixture(t, "get_live")}
	for _, c := range []struct {
		name   string
		script func(*fixture)
		call   func(*fixture) error
	}{
		{"RH-16_screen_reads_the_host_address", func(f *fixture) {
			f.runner.Expect(hcv("read", "--lines", "200", remoteAddr), testutil.Reply{Stdout: workingScreen})
		}, func(f *fixture) error { _, err := f.rt.Screen(ctx, remoteHandle); return err }},
		{"RH-16_prompt_reads_and_sends_to_the_host_address", func(f *fixture) {
			f.runner.Expect(hcv("read", "--lines", "6", remoteAddr), idleRead())
			f.runner.Expect(hcv("send", "--json", remoteAddr, prompt), testutil.Reply{Stdout: remoteFixture(t, "sent")})
			f.runner.Expect(hcv("read", "--lines", "6", remoteAddr), idleRead())
		}, func(f *fixture) error { return f.rt.Prompt(ctx, remoteHandle, prompt) }},
		{"RH-16_press_keys_the_host_address", func(f *fixture) {
			f.runner.Expect(hcv("keys", "--json", remoteAddr, "enter"), testutil.Reply{Stdout: remoteFixture(t, "keys")})
		}, func(f *fixture) error { return f.rt.Press(ctx, remoteHandle, hc.KeyEnter) }},
		{"RH-16_type_forces_text_to_the_host_address", func(f *fixture) {
			f.runner.Expect(hcv("send", "--force", "--json", remoteAddr, "blue"), testutil.Reply{Stdout: remoteFixture(t, "sent")})
		}, func(f *fixture) error { return f.rt.Type(ctx, remoteHandle, "blue") }},
		{"RH-16_stop_gets_kills_and_removes_the_host_address", func(f *fixture) {
			f.runner.Expect(hcv("get", "--json", remoteAddr), live)
			f.runner.Expect(hcv("kill", "--json", remoteAddr), testutil.Reply{Stdout: `{}`})
			f.runner.Expect(hcv("rm", "--json", remoteAddr), testutil.Reply{Stdout: removed})
		}, func(f *fixture) error { return f.rt.Stop(ctx, remoteHandle) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.script(f)
			if err := c.call(f); err != nil {
				t.Fatalf("call: %v", err)
			}
			f.runner.Done()
		})
	}
	t.Run("RH-16_observe_opens_the_events_of_the_host_address", func(t *testing.T) {
		f := newFixture(t)
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		if _, err := f.rt.Observe(cctx, remoteHandle); err != nil {
			t.Fatalf("Observe: %v", err)
		}
		s := <-f.streamer.opens
		if got := strings.Join(s.cmd.Argv, " "); got != "hc events --json --terminal "+remoteAddr {
			t.Errorf("stream argv = %q, want the host address", got)
		}
		s.answer <- nil
	})
	t.Run("RH-16_start_qualifies_a_bare_answer_with_the_host", func(t *testing.T) {
		f := newFixture(t)
		s := spec
		s.Host = remoteHost
		argv := append(hcv("run", "--bg", "--json", "--no-parent", "--no-notify", "--on", remoteHost), runArgv[6:]...)
		f.runner.Expect(argv, testutil.Reply{Stdout: runAnswer})
		done := f.startAsync(s)
		st := <-f.streamer.opens
		if got := strings.Join(st.cmd.Argv, " "); got != "hc events --json --terminal "+remoteAddr {
			t.Errorf("stream argv = %q, want the host address", got)
		}
		st.answer <- nil
		f.wait(t, cfg.ReadyWindow)
		st.lines <- strings.Replace(snapshot(1, "live", workingRun), `"t7"`, `"`+remoteAddr+`"`, 1)
		if res := <-done; res.err != nil || res.handle.Pane != remoteAddr {
			t.Errorf("Start = %+v, %v; want pane %s", res.handle, res.err, remoteAddr)
		}
		f.runner.Done()
	})
	t.Run("RH-16_name_taken_looks_up_host_slash_agent", func(t *testing.T) {
		f := newFixture(t)
		s := spec
		s.Host = remoteHost
		argv := append(hcv("run", "--bg", "--json", "--no-parent", "--no-notify", "--on", remoteHost), runArgv[6:]...)
		f.runner.Expect(argv, hcErr("name_taken", 1))
		f.runner.Expect(hcv("get", "--json", remoteHost+"/"+agent), testutil.Reply{Stdout: remoteFixture(t, "get_other_run")})
		res := <-f.startAsync(s)
		if !errors.Is(res.err, runtime.ErrAgentTaken) {
			t.Fatalf("Start = %v, want ErrAgentTaken", res.err)
		}
		f.runner.Done()
	})
	t.Run("RH-16_machine_unknown_keeps_its_error", func(t *testing.T) {
		f := newFixture(t)
		s := spec
		s.Host = remoteHost
		argv := append(hcv("run", "--bg", "--json", "--no-parent", "--no-notify", "--on", remoteHost), runArgv[6:]...)
		f.runner.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: remoteFixture(t, "machine_unknown_error")})
		res := <-f.startAsync(s)
		if !errors.Is(res.err, runtime.ErrInvalidSpec) {
			t.Fatalf("Start = %v, want ErrInvalidSpec", res.err)
		}
		mustContain(t, res.err, remoteHost, "hc machine add")
		f.runner.Done()
	})
}

// TestRH16RemoteOffline checks that an offline machine is an unknown status, never a finished or gone run (RH-16).
func TestRH16RemoteOffline(t *testing.T) {
	ctx := context.Background()
	offline := testutil.Reply{ExitCode: 1, Stderr: remoteFixture(t, "offline_error")}
	getArgv := hcv("get", "--json", remoteAddr)
	t.Run("RH-16_stop_on_an_offline_machine_is_status_unknown", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(getArgv, offline)
		err := f.rt.Stop(ctx, remoteHandle)
		if !errors.Is(err, runtime.ErrStatusUnknown) {
			t.Fatalf("Stop = %v, want ErrStatusUnknown", err)
		}
		mustContain(t, err, remoteAddr)
		f.runner.Done()
	})
	t.Run("RH-16_name_taken_on_an_offline_machine_is_status_unknown", func(t *testing.T) {
		f := newFixture(t)
		s := spec
		s.Host = remoteHost
		argv := append(hcv("run", "--bg", "--json", "--no-parent", "--no-notify", "--on", remoteHost), runArgv[6:]...)
		f.runner.Expect(argv, hcErr("name_taken", 1))
		f.runner.Expect(hcv("get", "--json", remoteHost+"/"+agent), offline)
		res := <-f.startAsync(s)
		if !errors.Is(res.err, runtime.ErrStatusUnknown) {
			t.Fatalf("Start = %v, want ErrStatusUnknown", res.err)
		}
		f.runner.Done()
	})
	t.Run("RH-16_observe_giving_up_on_an_offline_machine_is_unreachable_not_gone", func(t *testing.T) {
		f := newFixture(t)
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		ch, err := f.rt.Observe(cctx, remoteHandle)
		if err != nil {
			t.Fatalf("Observe: %v", err)
		}
		f.runner.Expect(getArgv, offline)
		for range cfg.ReadRetries {
			f.refuse(errors.New("ssh down"))
			f.waitAndPass(t, cfg.ReadRetryInterval)
		}
		f.refuse(errors.New("ssh down"))
		ev := <-ch
		if ev.Type != runtime.RunEventUnreachable || !errors.Is(ev.Err, runtime.ErrStatusUnknown) {
			t.Errorf("event = %+v, want unreachable wrapping ErrStatusUnknown", ev)
		}
		f.runner.Done()
	})
}

// TestRH16RemoteSpecValidation refuses a remote spec with a path under the control host's run directory (RH-16).
func TestRH16RemoteSpecValidation(t *testing.T) {
	c := hc.DefaultConfig()
	c.LocalRunDir = localRunsDir
	base := spec
	base.Host = remoteHost
	base.Worktree = "/srv/fanin/proj-wt"
	base.MCPConfig = "/srv/fanin/runs/T-3-run-1/mcp.json"
	for name, mut := range map[string]func(*runtime.RunSpec){
		"Worktree":  func(s *runtime.RunSpec) { s.Worktree = localRunsDir + "/T-3-run-1/wt" },
		"MCPConfig": func(s *runtime.RunSpec) { s.MCPConfig = localRunsDir + "/T-3-run-1/mcp.json" },
		"Settings":  func(s *runtime.RunSpec) { s.Settings = localRunsDir + "/T-3-run-1/settings.json" },
		"SkillDir":  func(s *runtime.RunSpec) { s.SkillDir = localRunsDir + "/T-3-run-1/skills" },
		"PathDir":   func(s *runtime.RunSpec) { s.PathDir = localRunsDir + "/shims/../shims" },
	} {
		t.Run("RH-16_"+name+"_under_the_local_run_dir_is_invalid", func(t *testing.T) {
			f := newFixtureWith(t, c)
			s := base
			mut(&s)
			res := <-f.startAsync(s)
			if !errors.Is(res.err, runtime.ErrInvalidSpec) {
				t.Fatalf("Start = %v, want ErrInvalidSpec", res.err)
			}
			mustContain(t, res.err, name, localRunsDir)
			if calls := f.runner.Calls(); len(calls) != 0 {
				t.Errorf("hc calls = %v, want none", calls)
			}
		})
	}
	t.Run("RH-16_remote_paths_pass_and_a_local_run_may_use_the_run_dir", func(t *testing.T) {
		f := newFixtureWith(t, c)
		local := spec
		local.MCPConfig = localRunsDir + "/T-3-run-1/mcp.json"
		argv := slices.Clone(runArgv)
		argv[slices.Index(argv, mcpFile)] = local.MCPConfig
		f.runner.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: `{"error":{"kind":"invalid_params","message":"x","hint":"y"}}`})
		res := <-f.startAsync(local)
		if res.err == nil || strings.Contains(res.err.Error(), "control host's run directory") {
			t.Errorf("Start = %v, want hc's own refusal, not the run-dir check", res.err)
		}
		f.runner.Done()
	})
}
