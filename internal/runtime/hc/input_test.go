package hc_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/safego"
)

// TestPrompt covers a sent, a refused and a failed prompt (see SCENARIOS HC-7, HC-8).
func TestPrompt(t *testing.T) {
	ctx := context.Background()
	t.Run("HC-7_sent", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: `{"started":true,"status":"working","turn":2}`})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		if err := f.rt.Prompt(ctx, want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		f.runner.Done()
	})
	for _, c := range []struct {
		name    string
		reply   testutil.Reply
		want    error
		retried bool
	}{
		{"HC-7_blocked_is_refused", hcErr("blocked", 9), runtime.ErrPromptRefused, false},
		{"HC-7_finished_is_refused", hcErr("finished", 11), runtime.ErrPromptRefused, false},
		{"HC-7_not_found_is_refused", hcErr("not_found", 3), runtime.ErrPromptRefused, false},
		{"HC-7_status_mismatch_is_refused", hcErr("status_mismatch", 10), runtime.ErrPromptRefused, false},
		{"HC-7_cancelled_is_refused", hcErr("cancelled", 1), runtime.ErrPromptRefused, false},
		{"HC-8_unreachable_hc", hcErr("unavailable", 1), runtime.ErrUnreachable, true},
		{"HC-8_unreadable_answer", testutil.Reply{ExitCode: 1, Stderr: "segfault"}, runtime.ErrUnreachable, true},
		{"HC-8_no_hc", testutil.Reply{Err: errors.New("exec: hc not found")}, runtime.ErrUnreachable, true},
		{"HC-8_timeout", testutil.Reply{Err: &runtime.TimeoutError{Argv: sendArgv}}, runtime.ErrUnreachable, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.runner.Expect(readArgv(hc.InputLines), idleRead())
			f.runner.Expect(sendArgv, c.reply)
			if c.retried {
				f.runner.Expect(readArgv(hc.InputLines), idleRead())
				f.runner.Expect(sendArgv, c.reply)
			}
			err := f.rt.Prompt(ctx, want, prompt)
			if !errors.Is(err, c.want) {
				t.Fatalf("Prompt = %v, want %v", err, c.want)
			}
			mustContain(t, err, agent, addr)
			for _, call := range f.runner.Calls() {
				if slices.Contains(call.Argv, "--force") {
					t.Errorf("call %q carries --force", call.Argv)
				}
			}
			f.runner.Done()
		})
	}
	t.Run("HC-20_send_refused_after_idle_terminal_succeeds_after_the_read", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, hcErr("unreachable", 1))
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: sentReply})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		if err := f.rt.Prompt(ctx, want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		f.runner.Done()
	})
	t.Run("HC-21_gone_terminal_is_named_gone", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), hcErr("not_found", 3))
		err := f.rt.Prompt(ctx, want, prompt)
		if !errors.Is(err, runtime.ErrTerminalGone) || !errors.Is(err, runtime.ErrPromptRefused) {
			t.Fatalf("Prompt = %v, want ErrTerminalGone and ErrPromptRefused", err)
		}
		f.runner.Done()
	})
	t.Run("HC-21_send_not_found_is_gone", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, hcErr("not_found", 3))
		if err := f.rt.Prompt(ctx, want, prompt); !errors.Is(err, runtime.ErrTerminalGone) {
			t.Fatalf("Prompt = %v, want ErrTerminalGone", err)
		}
		f.runner.Done()
	})
	t.Run("HC-25_not_found_on_the_read_after_the_send_is_gone", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: sentReply})
		f.runner.Expect(readArgv(hc.InputLines), hcErr("not_found", 3))
		if err := f.rt.Prompt(ctx, want, prompt); !errors.Is(err, runtime.ErrTerminalGone) {
			t.Fatalf("Prompt = %v, want ErrTerminalGone", err)
		}
		f.runner.Done()
	})
	t.Run("HC-20_refused_again_after_the_read_is_unreachable", func(t *testing.T) {
		f := newFixture(t)
		for range 2 {
			f.runner.Expect(readArgv(hc.InputLines), idleRead())
			f.runner.Expect(sendArgv, hcErr("unreachable", 1))
		}
		err := f.rt.Prompt(ctx, want, prompt)
		if !errors.Is(err, runtime.ErrUnreachable) {
			t.Fatalf("Prompt = %v, want ErrUnreachable", err)
		}
		mustContain(t, err, "twice", agent, addr)
		f.runner.Done()
	})
	t.Run("HC-7_refusal_keeps_hc_kind_and_message", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, hcErr("blocked", 9))
		err := f.rt.Prompt(ctx, want, prompt)
		mustContain(t, err, "blocked", "blocked happened")
		var ee *runtime.ExitError
		if !errors.As(err, &ee) || ee.Code != 9 {
			t.Errorf("Prompt = %v, want the wrapped exit 9", err)
		}
	})
}

func TestPress(t *testing.T) {
	ctx := context.Background()
	keyArgv := hcv("keys", "--json", addr, "2")
	t.Run("OA-1_key_sent", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(keyArgv, testutil.Reply{Stdout: `{"status":"working","turn":3}`})
		if err := f.rt.Press(ctx, want, "2"); err != nil {
			t.Fatalf("Press: %v", err)
		}
		f.runner.Done()
	})
	for _, c := range []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"OA-3_finished_is_refused", hcErr("finished", 11), runtime.ErrPromptRefused},
		{"OA-3_not_found_is_refused", hcErr("not_found", 3), runtime.ErrPromptRefused},
		{"OA-3_invalid_key_is_invalid_spec", hcErr("invalid_params", 2), runtime.ErrInvalidSpec},
		{"OA-3_unreachable_hc", hcErr("unavailable", 1), runtime.ErrUnreachable},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.runner.Expect(keyArgv, c.reply)
			if err := f.rt.Press(ctx, want, "2"); !errors.Is(err, c.want) {
				t.Fatalf("Press = %v, want %v", err, c.want)
			}
			f.runner.Done()
		})
	}
}

// TestType covers a typed, a refused and a failed free-text dialog answer (see SCENARIOS OA-21).
func TestType(t *testing.T) {
	ctx := context.Background()
	typeArgv := hcv("send", "--force", "--json", addr, "use blue")
	t.Run("OA-21_text_sent_into_the_dialog", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(typeArgv, testutil.Reply{Stdout: `{"started":true,"status":"working","turn":3}`})
		if err := f.rt.Type(ctx, want, "use blue"); err != nil {
			t.Fatalf("Type: %v", err)
		}
		f.runner.Done()
	})
	for _, c := range []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"OA-21_finished_is_refused", hcErr("finished", 11), runtime.ErrPromptRefused},
		{"OA-21_not_found_is_refused", hcErr("not_found", 3), runtime.ErrPromptRefused},
		{"OA-21_unreachable_hc", hcErr("unavailable", 1), runtime.ErrUnreachable},
		{"OA-21_unreadable_answer", testutil.Reply{ExitCode: 1, Stderr: "segfault"}, runtime.ErrUnreachable},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.runner.Expect(typeArgv, c.reply)
			err := f.rt.Type(ctx, want, "use blue")
			if !errors.Is(err, c.want) {
				t.Fatalf("Type = %v, want %v", err, c.want)
			}
			mustContain(t, err, agent, addr)
			f.runner.Done()
		})
	}
}

func TestStop(t *testing.T) {
	ctx := context.Background()
	getArgv := hcv("get", "--json", addr)
	for _, c := range []struct {
		name    string
		script  func(*fixture)
		wantErr bool
	}{
		{"FP-7_kill_then_rm", func(f *fixture) { f.stopScript() }, false},
		{"FP-7_finished_is_only_removed", func(f *fixture) {
			f.runner.Expect(getArgv, testutil.Reply{Stdout: getAnswer("finished")})
			f.runner.Expect(rmArgv, testutil.Reply{Stdout: removed})
		}, false},
		{"FP-7_gone_is_done", func(f *fixture) { f.runner.Expect(getArgv, hcErr("not_found", 3)) }, false},
		{"FP-7_kill_not_found_is_done", func(f *fixture) {
			f.runner.Expect(getArgv, testutil.Reply{Stdout: getAnswer("live")})
			f.runner.Expect(killArgv, hcErr("not_found", 3))
		}, false},
		{"FP-7_rm_live_is_an_error", func(f *fixture) {
			f.runner.Expect(getArgv, testutil.Reply{Stdout: getAnswer("live")})
			f.runner.Expect(killArgv, testutil.Reply{Stdout: `{}`})
			f.runner.Expect(rmArgv, hcErr("live", 1))
		}, true},
		{"MG-7_other_run_label_is_never_touched", func(f *fixture) {
			f.runner.Expect(getArgv, testutil.Reply{Stdout: `{"address":"t7","state":"live","labels":{"fanin.run":"T-9-run-1"}}`})
		}, true},
		{"FP-7_unreachable_hc", func(f *fixture) { f.runner.Expect(getArgv, hcErr("unavailable", 1)) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.script(f)
			err := f.rt.Stop(ctx, want)
			if (err != nil) != c.wantErr {
				t.Fatalf("Stop = %v, want error %t", err, c.wantErr)
			}
			if err != nil {
				mustContain(t, err, addr)
			}
			f.runner.Done()
		})
	}
	t.Run("FP-7_no_address_is_invalid_spec", func(t *testing.T) {
		f := newFixture(t)
		if err := f.rt.Stop(ctx, runtime.RunHandle{Agent: agent, Runtime: runtime.RuntimeHC}); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Stop = %v, want ErrInvalidSpec", err)
		}
	})
}

var _ runtime.WorkerRuntime = (*hc.Runtime)(nil)

// unsentRead is the input box with fanin's paste still in it.
func unsentRead() testutil.Reply {
	return testutil.Reply{Stdout: "done\n❯ [Pasted text #1 +21 lines]\n"}
}

// promptServed runs Prompt, advancing the clock past every wait, and returns the waits and the error.
func (f *fixture) promptServed() ([]time.Duration, error) {
	done := make(chan error, 1)
	safego.Go(context.Background(), logger, func(ctx context.Context) { done <- f.rt.Prompt(ctx, want, prompt) })
	var waits []time.Duration
	for {
		select {
		case d := <-f.clock.waits:
			waits = append(waits, d)
			f.clock.Advance(d)
		case err := <-done:
			return waits, err
		}
	}
}

// TestPromptConfirmsSubmit covers a sent text left in the input box (see SCENARIOS HC-22).
func TestPromptConfirmsSubmit(t *testing.T) {
	t.Run("HC-22_a_dropped_enter_is_retried_without_a_second_paste", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: idleUnstarted})
		f.runner.Expect(readArgv(hc.InputLines), unsentRead())
		f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterWorking})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		waits, err := f.promptServed()
		if err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		if !slices.Equal(waits, []time.Duration{hc.DefaultWorkCheckInterval}) {
			t.Errorf("waits = %v, want one check interval", waits)
		}
		f.runner.Done()
		if n := countCalls(f, sendArgv); n != 1 {
			t.Errorf("sends = %d, want one paste", n)
		}
	})
	t.Run("HC-22_a_terminal_that_never_takes_the_enter_fails_the_send", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: idleUnstarted})
		f.runner.Expect(readArgv(hc.InputLines), unsentRead())
		for range hc.DefaultUnsentEnters {
			f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterIdle})
			f.runner.Expect(readArgv(hc.InputLines), unsentRead())
		}
		_, err := f.promptServed()
		if !errors.Is(err, runtime.ErrNotSubmitted) {
			t.Fatalf("Prompt = %v, want ErrNotSubmitted", err)
		}
		mustContain(t, err, taskID, addr, "status idle")
		f.runner.Done()
		if n := countCalls(f, sendArgv); n != 1 {
			t.Errorf("sends = %d, want one paste", n)
		}
	})
}

// idleUnstarted is hc send's answer when the worker stayed idle.
const idleUnstarted = `{"started":false,"status":"idle","turn":1}`

// titledBox is claude's input box as a fanin worker (--name) draws it: a titled border, a no-break space after ❯.
func titledBox(input string) string {
	return "⏺ Done.\n\n──────── fanin · fix(runtime): a nudge · fanin-706-1 ─\n❯\u00a0" + input +
		"\n────────────────\n  fanin fanin-706-run-1 · context 11%\n  ⏵⏵ auto mode on (shift+tab to cycle)\n"
}

// TestPromptConfirmsTitledBox covers the confirm step on claude's real input box (see SCENARIOS HC-23).
func TestPromptConfirmsTitledBox(t *testing.T) {
	pasted := testutil.Reply{Stdout: titledBox("[Pasted text #2 +15 lines]")}
	idle := testutil.Reply{Stdout: idleUnstarted}
	t.Run("HC-23_a_collapsed_paste_on_an_idle_worker_gets_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, idle)
		f.runner.Expect(readArgv(hc.InputLines), pasted)
		f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterWorking})
		f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: titledBox("")})
		if _, err := f.promptServed(); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		f.runner.Done()
	})
	t.Run("HC-23_the_prompt_inline_in_the_box_gets_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, idle)
		f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: titledBox(prompt)})
		f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterWorking})
		f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: titledBox("")})
		if _, err := f.promptServed(); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		f.runner.Done()
	})
	t.Run("HC-23_a_terminal_that_never_takes_the_paste_names_the_error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, idle)
		f.runner.Expect(readArgv(hc.InputLines), pasted)
		for range hc.DefaultUnsentEnters {
			f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterIdle})
			f.runner.Expect(readArgv(hc.InputLines), pasted)
		}
		_, err := f.promptServed()
		if !errors.Is(err, runtime.ErrNotSubmitted) {
			t.Fatalf("Prompt = %v, want ErrNotSubmitted", err)
		}
		mustContain(t, err, taskID, addr, "status idle")
		f.runner.Done()
	})
	t.Run("HC-23_a_grey_suggestion_in_the_box_gets_no_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: sentReply})
		f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: titledBox("yes, write them now")})
		if _, err := f.promptServed(); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		f.runner.Done()
		if n := countCalls(f, enterArgv); n != 0 {
			t.Errorf("Enters = %d, want none on a suggestion", n)
		}
	})
}

func countCalls(f *fixture, argv []string) int {
	n := 0
	for _, c := range f.runner.Calls() {
		if slices.Equal(c.Argv, argv) {
			n++
		}
	}
	return n
}
