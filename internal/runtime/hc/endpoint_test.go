package hc_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	endpointKey   = "sk-endpoint-0123456789"
	endpointShims = "/srv/shims"
)

func endpointSpec(t *testing.T) runtime.RunSpec {
	t.Helper()
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte(endpointKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := spec
	s.Model = "coder"
	s.Endpoint = &runtime.Endpoint{BaseURL: "http://127.0.0.1:8080", Model: "qwen", ConfigDir: "/srv/claude-local", KeyFile: key}
	return s
}

// see SCENARIOS MC-18, MC-24
func TestStartEndpoint(t *testing.T) {
	t.Run("MC-18_the_launch_sets_the_endpoint_and_wraps_claude", func(t *testing.T) {
		f := newFixture(t)
		s := endpointSpec(t)
		s.TempDir, s.PathDir, s.SkillDir = "/srv/tmp/run", endpointShims, "/srv/skills"
		claude := slices.Concat([]string{"claude", "--permission-mode", "default"}, launch[3:6],
			[]string{"--add-dir", "/srv/skills", "--plugin-dir", "/srv/skills/.claude", "--model", "qwen"}, launch[6:])
		argv := slices.Concat(runArgv[:len(runArgv)-len(launch)], []string{"env", "TMPDIR=/srv/tmp/run", "CLAUDE_CODE_TMPDIR=/srv/tmp/run"},
			s.Endpoint.Env(), []string{"sh", "-c", `PATH="$0:$PATH" exec "$@"`, endpointShims}, s.Endpoint.Wrap(claude))
		f.runner.Expect(argv, testutil.Reply{Stdout: runAnswer})
		done := f.startAsync(s)
		l := f.ready(t)
		l.lines <- snapshot(1, "live", workingRun)
		if res := <-done; res.err != nil {
			t.Fatalf("Start: %v", res.err)
		}
		f.runner.Done()
		if strings.Contains(strings.Join(f.runner.Calls()[0].Argv, " "), endpointKey) {
			t.Error("the hc argv holds the key")
		}
	})
	t.Run("MC-24_a_missing_key_file_calls_no_hc", func(t *testing.T) {
		f := newFixture(t)
		s := endpointSpec(t)
		s.Endpoint.KeyFile += ".absent"
		res := <-f.startAsync(s)
		if !errors.Is(res.err, runtime.ErrEndpointKey) {
			t.Fatalf("Start = %v, want ErrEndpointKey", res.err)
		}
		mustContain(t, res.err, s.Endpoint.KeyFile)
		if diff := cmp.Diff(0, len(f.runner.Calls())); diff != "" {
			t.Errorf("hc calls (-want +got):\n%s", diff)
		}
	})
	t.Run("RH-16_a_remote_endpoint_path_under_the_local_run_directory_is_refused", func(t *testing.T) {
		cfg := hc.DefaultConfig()
		cfg.LocalRunDir = "/srv/state/runs"
		for _, set := range []func(*runtime.Endpoint){
			func(e *runtime.Endpoint) { e.ConfigDir = "/srv/state/runs/claude" },
			func(e *runtime.Endpoint) { e.KeyFile = "/srv/state/runs/key" },
		} {
			f := newFixtureWith(t, cfg)
			s := endpointSpec(t)
			s.Host = remoteHost
			set(s.Endpoint)
			res := <-f.startAsync(s)
			if !errors.Is(res.err, runtime.ErrInvalidSpec) {
				t.Errorf("Start = %v, want ErrInvalidSpec", res.err)
			}
			mustContain(t, res.err, "RunSpec.Endpoint.", "/srv/state/runs/")
		}
	})
}
