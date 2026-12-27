package headless_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const extraEnv = "A=1"

// see SCENARIOS MC-18, MC-19, MC-20
func TestRunEndpoint(t *testing.T) {
	ep := &runtime.Endpoint{BaseURL: "http://127.0.0.1:8080", Model: "qwen", ConfigDir: "/srv/claude-local"}
	t.Run("MC-18_the_run_is_wrapped_with_the_endpoint_environment", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		argv := slices.Clone(wantArgv)
		argv[slices.Index(argv, model)] = ep.Model
		argv = slices.Insert(argv, slices.Index(argv, ep.Model)+1, "--permission-mode", "default")
		rr.Expect(ep.Wrap(argv), testutil.Reply{Stdout: okJSON})
		s := spec()
		s.Env, s.Endpoint = []string{extraEnv}, ep
		if _, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(t.Context(), s); err != nil {
			t.Fatalf("Run: %v", err)
		}
		rr.Done()
		if diff := cmp.Diff(append([]string{extraEnv}, ep.Env()...), rr.Calls()[0].Env); diff != "" {
			t.Errorf("env (-want +got):\n%s", diff)
		}
	})
	t.Run("MC-19_a_missing_key_file_starts_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		bad := *ep
		bad.KeyFile = t.TempDir() + "/absent"
		s := spec()
		s.Endpoint = &bad
		got, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(t.Context(), s)
		if !errors.Is(err, runtime.ErrEndpointKey) || got.Usage != (headless.Usage{}) {
			t.Errorf("Run = %+v, %v; want no usage and ErrEndpointKey", got, err)
		}
		if n := len(rr.Calls()); n != 0 {
			t.Errorf("%d processes started, want none", n)
		}
	})
	t.Run("MC-19_an_endpoint_of_another_host_starts_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		elsewhere := *ep
		elsewhere.Host = "worker-b"
		s := spec()
		s.Endpoint = &elsewhere
		_, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(t.Context(), s)
		if n := len(rr.Calls()); !errors.Is(err, runtime.ErrInvalidSpec) || n != 0 {
			t.Errorf("Run = %v with %d processes; want ErrInvalidSpec and none", err, n)
		}
	})
	t.Run("MC-20_without_an_endpoint_argv_and_env_are_as_before", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(wantArgv, testutil.Reply{Stdout: okJSON})
		s := spec()
		s.Env = []string{extraEnv}
		if _, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(t.Context(), s); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if diff := cmp.Diff([]string{extraEnv}, rr.Calls()[0].Env); diff != "" {
			t.Errorf("env (-want +got):\n%s", diff)
		}
	})
}
