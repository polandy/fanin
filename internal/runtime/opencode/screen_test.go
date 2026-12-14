package opencode_test

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/opencode"
)

// screenInner is an inner runtime with a screen read.
type screenInner struct{ fakeInner }

func (s *screenInner) Screen(_ context.Context, h runtime.RunHandle) (string, error) {
	return "screen of " + h.Pane, nil
}

// TestAC20ScreenPassesThrough hands the live view's screen read to the inner runtime (see SCENARIOS AC-20).
func TestAC20ScreenPassesThrough(t *testing.T) {
	ctx := context.Background()
	r, _, plain, _ := newRig(t)
	if _, err := plain.Screen(ctx, runtime.RunHandle{Pane: "p1"}); !errors.Is(err, runtime.ErrNoScreen) {
		t.Errorf("Screen over an inner without a screen read = %v, want ErrNoScreen", err)
	}
	withScreen := opencode.New(&screenInner{}, r, opencode.DefaultConfig())
	got, err := withScreen.Screen(ctx, runtime.RunHandle{Pane: "p1"})
	if err != nil || got != "screen of p1" {
		t.Errorf("Screen = %q, %v; want the inner screen", got, err)
	}
	r.Done()
}
