//go:build integration

package hc_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/testutil/fakebin"
)

// execFixture drives the adapter over exec against the fake hc on PATH.
func execFixture(t *testing.T) *fixture {
	t.Helper()
	clk := &signalClock{Manual: clock.NewManual(start), waits: make(chan time.Duration)}
	return &fixture{clock: clk, rt: hc.New(exec.Runner{}, exec.Streamer{}, clk, logger, hc.DefaultConfig())}
}

func TestOverExecAgainstFakeHC(t *testing.T) {
	bin := fakebin.New(t)
	fake := bin.Fake(hc.Program)
	fake.On(runArgv[1:], fakebin.Answer{Stdout: runAnswer + "\n"})
	fake.On(eventsArgv[1:], fakebin.Answer{Stdout: snapshot(1, "live", workingRun) + "\n" +
		eventLine(2, "finished", `{"exit_code":0}`) + "\n"})
	fake.On(readArgv(hc.InputLines)[1:], fakebin.Answer{Stdout: "idle\n"})
	fake.On(sendArgv[1:], fakebin.Answer{Stderr: `{"error":{"kind":"blocked","message":"t7 is blocked","hint":"answer it"}}`,
		Exit: 9})
	bin.Install()

	t.Run("HC-3_start_over_exec", func(t *testing.T) {
		f := execFixture(t)
		done := f.startAsync(spec)
		f.wait(t, cfg.ReadyWindow)
		got := <-done
		if got.err != nil {
			t.Fatalf("Start: %v", got.err)
		}
		if diff := cmp.Diff(want, got.handle); diff != "" {
			t.Errorf("handle (-want +got):\n%s", diff)
		}
	})
	t.Run("HC-7_refused_send_over_exec", func(t *testing.T) {
		err := execFixture(t).rt.Prompt(t.Context(), want, prompt)
		var ee *runtime.ExitError
		if !errors.Is(err, runtime.ErrPromptRefused) || !errors.As(err, &ee) || ee.Code != 9 {
			t.Errorf("Prompt = %v, want ErrPromptRefused wrapping exit 9", err)
		}
		mustContain(t, err, "blocked", agent, addr)
	})
	t.Run("HC-16_observe_over_exec", func(t *testing.T) {
		f := execFixture(t)
		ch, err := f.rt.Observe(t.Context(), want)
		if err != nil {
			t.Fatal(err)
		}
		f.wait(t, cfg.HeartbeatMiss)
		var got []runtime.RunEventType
		for ev := range ch {
			got = append(got, ev.Type)
		}
		if diff := cmp.Diff([]runtime.RunEventType{runtime.RunEventWorking, runtime.RunEventGone}, got); diff != "" {
			t.Errorf("events (-want +got):\n%s", diff)
		}
	})
	var argvs [][]string
	for _, c := range bin.Calls(hc.Program) {
		argvs = append(argvs, c.Argv)
	}
	for _, a := range argvs {
		for _, w := range a {
			if w == "--force" {
				t.Errorf("hc called with --force: %v", a)
			}
		}
	}
}
