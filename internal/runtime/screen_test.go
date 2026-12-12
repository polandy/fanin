package runtime_test

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
)

// screened is a runtime that answers its name as the screen.
type screened struct{ named }

func (s screened) Screen(_ context.Context, h runtime.RunHandle) (string, error) {
	return s.name + " " + h.Pane, nil
}

// TestAC20SwitchScreen routes the live view's screen read by the handle (see SCENARIOS AC-20).
func TestAC20SwitchScreen(t *testing.T) {
	ctx := context.Background()
	var calls []string
	sw := runtime.Switch{
		runtime.RuntimeHerdr: screened{named{name: runtime.RuntimeHerdr, calls: &calls}},
		runtime.RuntimeHC:    named{name: runtime.RuntimeHC, calls: &calls},
	}
	got, err := sw.Screen(ctx, runtime.RunHandle{Pane: "p1"})
	if err != nil || got != "herdr p1" {
		t.Errorf("Screen(herdr) = %q, %v; want the herdr screen of p1", got, err)
	}
	if _, err := sw.Screen(ctx, runtime.RunHandle{Pane: "t1", Runtime: runtime.RuntimeHC}); !errors.Is(err, runtime.ErrNoScreen) {
		t.Errorf("Screen(hc without a screen read) = %v, want ErrNoScreen", err)
	}
	if _, err := sw.Screen(ctx, runtime.RunHandle{Pane: "x", Runtime: "zellij"}); !errors.Is(err, runtime.ErrInvalidSpec) {
		t.Errorf("Screen(unknown runtime) = %v, want ErrInvalidSpec", err)
	}
}
