package runtime_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
)

// named records which runtime got each call.
type named struct {
	name  string
	calls *[]string
}

func (n named) note(call string) { *n.calls = append(*n.calls, n.name+" "+call) }

func (n named) Start(_ context.Context, s runtime.RunSpec) (runtime.RunHandle, error) {
	n.note("start")
	return runtime.RunHandle{Agent: s.Agent, Pane: "p1"}, nil
}

func (n named) Prompt(context.Context, runtime.RunHandle, string) error { n.note("prompt"); return nil }
func (n named) Press(context.Context, runtime.RunHandle, string) error  { n.note("press"); return nil }
func (n named) Type(context.Context, runtime.RunHandle, string) error   { n.note("type"); return nil }
func (n named) Stop(context.Context, runtime.RunHandle) error           { n.note("stop"); return nil }

func (n named) Observe(context.Context, runtime.RunHandle) (<-chan runtime.RunEvent, error) {
	n.note("observe")
	return nil, nil
}

// TestSwitch covers the runtime pick by spec and by handle (see SCENARIOS HC-17).
func TestSwitch(t *testing.T) {
	ctx := context.Background()
	var calls []string
	sw := runtime.Switch{
		runtime.RuntimeHerdr: named{name: runtime.RuntimeHerdr, calls: &calls},
		runtime.RuntimeHC:    named{name: runtime.RuntimeHC, calls: &calls},
	}
	t.Run("HC-17_start_picks_by_spec_and_stamps_the_handle", func(t *testing.T) {
		calls = nil
		for _, tc := range []struct{ spec, want string }{
			{"", runtime.RuntimeHerdr}, {runtime.RuntimeHerdr, runtime.RuntimeHerdr}, {runtime.RuntimeHC, runtime.RuntimeHC},
		} {
			h, err := sw.Start(ctx, runtime.RunSpec{Agent: "a", Runtime: tc.spec})
			if err != nil || h.Runtime != tc.want {
				t.Errorf("Start(%q) = %+v, %v; want runtime %q", tc.spec, h, err, tc.want)
			}
		}
		if diff := cmp.Diff([]string{"herdr start", "herdr start", "hc start"}, calls); diff != "" {
			t.Errorf("calls (-want +got):\n%s", diff)
		}
	})
	t.Run("HC-17_handle_calls_follow_the_handle_not_the_config", func(t *testing.T) {
		calls = nil
		old, hc := runtime.RunHandle{Pane: "p"}, runtime.RunHandle{Pane: "t1", Runtime: runtime.RuntimeHC}
		for _, h := range []runtime.RunHandle{old, hc} {
			_, oerr := sw.Observe(ctx, h)
			for _, err := range []error{sw.Prompt(ctx, h, "x"), sw.Press(ctx, h, "1"), sw.Type(ctx, h, "t"), oerr, sw.Stop(ctx, h)} {
				if err != nil {
					t.Errorf("%s call: %v", h.Runtime, err)
				}
			}
		}
		want := []string{"herdr observe", "herdr prompt", "herdr press", "herdr type", "herdr stop",
			"hc observe", "hc prompt", "hc press", "hc type", "hc stop"}
		if diff := cmp.Diff(want, calls); diff != "" {
			t.Errorf("calls (-want +got):\n%s", diff)
		}
	})
	t.Run("HC-17_an_unknown_runtime_is_an_invalid_spec", func(t *testing.T) {
		calls = nil
		bad := runtime.RunHandle{Runtime: "tmux"}
		if _, err := sw.Start(ctx, runtime.RunSpec{Runtime: "tmux"}); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Start = %v, want ErrInvalidSpec", err)
		}
		for name, err := range map[string]error{
			"prompt": sw.Prompt(ctx, bad, "x"), "press": sw.Press(ctx, bad, "1"), "type": sw.Type(ctx, bad, "t"), "stop": sw.Stop(ctx, bad),
		} {
			if !errors.Is(err, runtime.ErrInvalidSpec) {
				t.Errorf("%s = %v, want ErrInvalidSpec", name, err)
			}
		}
		if _, err := sw.Observe(ctx, bad); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Observe = %v, want ErrInvalidSpec", err)
		}
		if len(calls) != 0 {
			t.Errorf("calls = %q, want none", calls)
		}
	})
}
