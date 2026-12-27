package headless_test

import (
	"errors"
	"os"
	"path/filepath"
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

// writeSettings writes the project settings of the repository at dir.
func writeSettings(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(dir, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS MC-18, MC-24, MC-25, MC-23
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
	t.Run("MC-23_the_repository_rules_go_along_as_denials", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		s := spec()
		s.Dir, s.Endpoint = t.TempDir(), ep
		writeSettings(t, s.Dir, `{"env":{"A":"1"},"permissions":{"allow":["Bash(ls)"],"deny":["Read(./.env)"],"ask":["Grep"]}}`)
		argv := slices.Clone(wantArgv)
		argv[slices.Index(argv, model)] = ep.Model
		argv = slices.Insert(argv, slices.Index(argv, ep.Model)+1, "--permission-mode", "default")
		rr.Expect(ep.Wrap(append(argv, "--settings", `{"permissions":{"deny":["Grep","Read(./.env)"]}}`)), testutil.Reply{Stdout: okJSON})
		if _, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(t.Context(), s); err != nil {
			t.Fatalf("Run: %v", err)
		}
		rr.Done()
	})
	t.Run("MC-23_rules_that_cannot_be_read_start_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		s := spec()
		s.Dir, s.Endpoint = t.TempDir(), ep
		writeSettings(t, s.Dir, "{")
		_, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(t.Context(), s)
		if n := len(rr.Calls()); !errors.Is(err, runtime.ErrRepoRules) || n != 0 {
			t.Errorf("Run = %v with %d processes; want ErrRepoRules and none", err, n)
		}
	})
	t.Run("MC-25_without_an_endpoint_the_repository_settings_are_left_to_claude", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(wantArgv, testutil.Reply{Stdout: okJSON})
		s := spec()
		s.Dir = t.TempDir()
		writeSettings(t, s.Dir, "{")
		if _, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(t.Context(), s); err != nil {
			t.Errorf("Run: %v", err)
		}
	})
	t.Run("MC-24_a_missing_key_file_starts_nothing", func(t *testing.T) {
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
	t.Run("MC-24_an_endpoint_of_another_host_starts_nothing", func(t *testing.T) {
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
	t.Run("MC-25_without_an_endpoint_argv_and_env_are_as_before", func(t *testing.T) {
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
