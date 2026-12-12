package hc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// TestAC20Screen reads the live view's screen with the observe probe's screen read (see SCENARIOS AC-20).
func TestAC20Screen(t *testing.T) {
	ctx := context.Background()
	t.Run("reads_the_screen", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: "working\n"})
		got, err := f.rt.Screen(ctx, runtime.RunHandle{Pane: addr, Runtime: runtime.RuntimeHC})
		if err != nil || got != "working\n" {
			t.Errorf("Screen = %q, %v; want the screen text", got, err)
		}
		f.runner.Done()
	})
	t.Run("failed_read_is_an_error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), hcErr("not_found", 1))
		_, err := f.rt.Screen(ctx, runtime.RunHandle{Pane: addr, Runtime: runtime.RuntimeHC})
		mustContain(t, err, addr)
		f.runner.Done()
	})
	t.Run("no_address_is_refused", func(t *testing.T) {
		f := newFixture(t)
		if _, err := f.rt.Screen(ctx, runtime.RunHandle{Runtime: runtime.RuntimeHC}); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Screen without an address = %v, want ErrInvalidSpec", err)
		}
		f.runner.Done()
	})
}
