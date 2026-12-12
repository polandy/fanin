package herdr_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/herdr"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const nudge = "your PR has a red check"

func TestPrompt(t *testing.T) {
	t.Run("AW-13_undeliverable_nudge_fails_at_once", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(hd("agent", "prompt", agent, nudge), testutil.Reply{Stderr: "agent not found", ExitCode: 1})

		err := f.rt.Prompt(context.Background(), want, nudge)
		if !errors.Is(err, runtime.ErrPromptRefused) {
			t.Fatalf("err = %v, want ErrPromptRefused", err)
		}
		var ee *runtime.ExitError
		if !errors.As(err, &ee) {
			t.Errorf("err = %v does not carry herdr's exit", err)
		}
		mustContain(t, err, "prompt to "+agent, "agent not found", pane)
		f.runner.Done()
		if n := len(f.runner.Calls()); n != 1 {
			t.Errorf("herdr called %d times, want 1 (no retry)", n)
		}
	})

	t.Run("AW-13_delivered_nudge", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(hd("agent", "prompt", agent, nudge), testutil.Reply{})
		f.runner.Expect(hd("pane", "read", pane, "--lines", fmt.Sprint(herdr.InputLines)), testutil.Reply{Stdout: "done\n❯ \n"})
		if err := f.rt.Prompt(context.Background(), want, nudge); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		f.runner.Done()
	})
}

func TestPress(t *testing.T) {
	t.Run("OA-1_presses_the_option_key", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(hd("agent", "send-keys", agent, "2"), testutil.Reply{})
		if err := f.rt.Press(context.Background(), want, "2"); err != nil {
			t.Fatalf("Press: %v", err)
		}
		f.runner.Done()
	})

	t.Run("OA-3_refused_key_fails_at_once", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(hd("agent", "send-keys", agent, "2"), testutil.Reply{Stderr: "agent not found", ExitCode: 1})
		err := f.rt.Press(context.Background(), want, "2")
		if !errors.Is(err, runtime.ErrPromptRefused) {
			t.Fatalf("err = %v, want ErrPromptRefused", err)
		}
		mustContain(t, err, "key 2 to "+agent, "agent not found", pane)
		f.runner.Done()
		if n := len(f.runner.Calls()); n != 1 {
			t.Errorf("herdr called %d times, want 1 (no retry)", n)
		}
	})
}

func TestType(t *testing.T) {
	const text = "use a table"
	typeArgv := hd("pane", "send-text", pane, text)

	t.Run("OA-21_types_into_the_pane_then_presses_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(typeArgv, testutil.Reply{})
		f.runner.Expect(enterArgv, testutil.Reply{})
		if err := f.rt.Type(context.Background(), want, text); err != nil {
			t.Fatalf("Type: %v", err)
		}
		f.runner.Done()
	})

	t.Run("OA-21_refused_text_fails_at_once_without_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(typeArgv, testutil.Reply{Stderr: "pane not found", ExitCode: 1})
		err := f.rt.Type(context.Background(), want, text)
		if !errors.Is(err, runtime.ErrPromptRefused) {
			t.Fatalf("err = %v, want ErrPromptRefused", err)
		}
		mustContain(t, err, agent, "pane not found", pane)
		f.runner.Done()
		if n := len(f.runner.Calls()); n != 1 {
			t.Errorf("herdr called %d times, want 1 (no Enter, no retry)", n)
		}
	})

	t.Run("OA-21_a_handle_without_a_pane_is_refused", func(t *testing.T) {
		f := newFixture(t)
		h := want
		h.Pane = ""
		if err := f.rt.Type(context.Background(), h, text); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Fatalf("err = %v, want ErrInvalidSpec", err)
		}
		if n := len(f.runner.Calls()); n != 0 {
			t.Errorf("herdr called %d times, want 0", n)
		}
	})
}

func TestStop(t *testing.T) {
	t.Run("FP-7_MG-7_closes_only_the_run_pane", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(getArgv, testutil.Reply{Stdout: working})
		f.runner.Expect(closeArgv, testutil.Reply{})
		if err := f.rt.Stop(context.Background(), want); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		f.runner.Done()
		if n := len(f.runner.Calls()); n != 2 {
			t.Errorf("herdr called %d times, want the agent check and the pane close", n)
		}
	})

	t.Run("FP-7_MG-7_on_the_run_host", func(t *testing.T) {
		f := newFixture(t)
		h := want
		h.Host = remoteHost
		f.runner.Expect(hdOn("agent", "get", agent), testutil.Reply{Stdout: working})
		f.runner.Expect(hdOn("pane", "close", pane), testutil.Reply{})
		if err := f.rt.Stop(context.Background(), h); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		f.runner.Done()
	})

	t.Run("SW-11_a_failed_close_of_a_gone_agent_is_nil", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(getArgv, testutil.Reply{Stdout: working})
		f.runner.Expect(closeArgv, testutil.Reply{Stderr: noSuchPane, ExitCode: 1})
		f.runner.Expect(getArgv, testutil.Reply{Stderr: noSuchAgent, ExitCode: 1})
		f.runner.Expect(listArgv, testutil.Reply{Stdout: noAgents})
		if err := f.rt.Stop(context.Background(), want); err != nil {
			t.Fatalf("Stop of a gone agent = %v, want nil", err)
		}
		f.runner.Done()
	})

	t.Run("SW-11_a_failed_close_of_an_unknown_agent_is_an_error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(getArgv, testutil.Reply{Stdout: working})
		f.runner.Expect(closeArgv, testutil.Reply{Stderr: noSuchPane, ExitCode: 1})
		f.runner.Expect(getArgv, testutil.Reply{Stderr: "socket closed", ExitCode: 1})
		f.runner.Expect(listArgv, testutil.Reply{Stderr: "socket closed", ExitCode: 1})
		mustContain(t, f.rt.Stop(context.Background(), want), pane, noSuchPane)
		f.runner.Done()
	})

	t.Run("FP-7_failed_close_is_an_error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(getArgv, testutil.Reply{Stdout: working})
		f.runner.Expect(closeArgv, testutil.Reply{Stderr: noSuchPane, ExitCode: 1})
		f.runner.Expect(getArgv, testutil.Reply{Stdout: working})
		err := f.rt.Stop(context.Background(), want)
		mustContain(t, err, pane, noSuchPane)
		f.runner.Done()
	})

	t.Run("WD-23_a_gone_agent_counts_as_closed", func(t *testing.T) {
		f := newFixture(t)
		f.agentGone()
		if err := f.rt.Stop(context.Background(), want); err != nil {
			t.Fatalf("Stop = %v, want nil for a gone agent", err)
		}
		f.runner.Done()
		if n := len(f.runner.Calls()); n != 2 {
			t.Errorf("herdr called %d times, want no pane close", n)
		}
	})

	t.Run("WD-23_a_pane_now_held_by_another_agent_is_left_untouched", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(getArgv, testutil.Reply{Stdout: `{"result":{"agent":{"agent_status":"idle","pane_id":"w4:p1"}}}`})
		if err := f.rt.Stop(context.Background(), want); err != nil {
			t.Fatalf("Stop = %v, want nil: the run's pane is gone", err)
		}
		f.runner.Done()
		if n := len(f.runner.Calls()); n != 1 {
			t.Errorf("herdr called %d times, want no pane close", n)
		}
	})

	t.Run("WD-23_an_unknown_agent_status_closes_nothing", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(getArgv, testutil.Reply{Stderr: "server gone", ExitCode: 1})
		f.runner.Expect(listArgv, testutil.Reply{Stderr: "server gone", ExitCode: 1})
		if err := f.rt.Stop(context.Background(), want); !errors.Is(err, runtime.ErrStatusUnknown) {
			t.Fatalf("Stop = %v, want ErrStatusUnknown", err)
		}
		f.runner.Done()
		if n := len(f.runner.Calls()); n != 2 {
			t.Errorf("herdr called %d times, want no pane close", n)
		}
	})

	t.Run("MG-7_without_a_pane_closes_nothing", func(t *testing.T) {
		f := newFixture(t)
		h := want
		h.Pane = ""
		err := f.rt.Stop(context.Background(), h)
		if !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Fatalf("err = %v, want ErrInvalidSpec", err)
		}
		if n := len(f.runner.Calls()); n != 0 {
			t.Errorf("herdr called %d times, want 0", n)
		}
	})
}
