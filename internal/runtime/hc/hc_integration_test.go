//go:build integration && linux

package hc_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/runtime/hc"
)

// fakeConnectScript is an `hc connect` that answers each request line by its method and logs it.
const fakeConnectScript = `#!/bin/sh
[ "$1" = connect ] || { echo "fake hc: unexpected $*" >&2; exit 2; }
log="$(dirname "$0")/requests.log"
answer() { printf '{"jsonrpc":"2.0","id":%%s,"result":%%s}\n' "$id" "$1"; }
while IFS= read -r line; do
	printf '%%s\n' "$line" >>"$log"
	id=$(printf '%%s\n' "$line" | sed -n 's/^.*"id":\([0-9]*\).*$/\1/p')
	case "$line" in
	*'"method":"hello"'*) answer '{"generation":1,"version":"0.1.22"}' ;;
	*'"method":"terminal.run"'*) answer %s ;;
	*'"method":"terminal.read"'*) answer %s ;;
	*'"method":"terminal.send"'*)
		printf '{"jsonrpc":"2.0","id":%%s,"error":{"code":-32000,"message":"t7 is blocked","data":{"kind":"blocked","hint":"answer it"}}}\n' "$id" ;;
	*'"method":"events.subscribe"'*) answer %s; printf '%%s\n' %s ;;
	*) printf '{"jsonrpc":"2.0","id":%%s,"error":{"code":-32601,"message":"no such method"}}\n' "$id" ;;
	esac
done
`

// installFakeHC puts the fake hc first on PATH and returns the file its requests are logged to.
func installFakeHC(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := fmt.Sprintf(fakeConnectScript, shQuote(runAnswer), shQuote(readResult("idle\n")),
		shQuote(snapshot(1, "live", workingRun)), shQuote(eventLine(2, "finished", `{"exit_code":0}`)))
	if err := os.WriteFile(filepath.Join(dir, hc.Program), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return filepath.Join(dir, "requests.log")
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// execFixture drives the adapter over exec against the fake hc on PATH.
func execFixture(t *testing.T) *fixture {
	t.Helper()
	clk := &signalClock{Manual: clock.NewManual(start), waits: make(chan time.Duration)}
	rt := hc.New(exec.Dialer{Log: logger}, clk, logger, hc.DefaultConfig())
	t.Cleanup(func() { rt.Close(t.Context()) })
	return &fixture{clock: clk, rt: rt}
}

func TestOverExecAgainstFakeHC(t *testing.T) {
	requests := installFakeHC(t)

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
		var he *hc.Error
		if !errors.Is(err, runtime.ErrPromptRefused) || !errors.As(err, &he) || he.Kind != kindBlocked {
			t.Errorf("Prompt = %v, want ErrPromptRefused wrapping the hc error of kind blocked", err)
		}
		mustContain(t, err, kindBlocked, agent, addr)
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
	log, err := os.ReadFile(requests)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if strings.Contains(l, `"force":true`) {
			t.Errorf("hc called with force: %s", l)
		}
	}
}
