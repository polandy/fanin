package herdr_test

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/herdr"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// TestAC20Screen reads the live view's screen with the observe probe's pane read (see SCENARIOS AC-20).
func TestAC20Screen(t *testing.T) {
	ctx := context.Background()
	t.Run("reads_the_pane_tail", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(hdOn("pane", "read", pane, "--lines", "200"), testutil.Reply{Stdout: "⏺ working\n"})
		got, err := f.rt.Screen(ctx, runtime.RunHandle{Host: remoteHost, Agent: agent, Pane: pane})
		if err != nil || got != "⏺ working\n" {
			t.Errorf("Screen = %q, %v; want the pane text", got, err)
		}
		f.runner.Done()
	})
	t.Run("failed_read_is_an_error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(hd("pane", "read", pane, "--lines", "200"), testutil.Reply{Stderr: noSuchPane, ExitCode: 1})
		_, err := f.rt.Screen(ctx, runtime.RunHandle{Agent: agent, Pane: pane})
		mustContain(t, err, pane, noSuchPane)
		f.runner.Done()
	})
	t.Run("no_pane_is_refused", func(t *testing.T) {
		f := newFixture(t)
		if _, err := f.rt.Screen(ctx, runtime.RunHandle{Agent: agent}); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Screen without a pane = %v, want ErrInvalidSpec", err)
		}
		f.runner.Done()
	})
	var _ runtime.ScreenReader = (*herdr.Runtime)(nil)
}
