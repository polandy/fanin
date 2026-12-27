package herdr_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/herdr"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const endpointKey = "sk-endpoint-0123456789"

// endpointFixture is a fixture with a shim directory and a spec of an endpoint kind.
func endpointFixture(t *testing.T) (*fixture, runtime.RunSpec, string) {
	t.Helper()
	dir := t.TempDir()
	key, shims := filepath.Join(dir, "key"), filepath.Join(dir, "it's a dir", "claude-bin")
	if err := os.WriteFile(key, []byte(endpointKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	cfg := herdr.DefaultConfig()
	cfg.ShimDir = shims
	f.clock = &signalClock{Manual: clock.NewManual(start), waits: f.clock.waits}
	f.rt = herdr.New(f.runner, f.clock, logger, cfg)
	s := spec
	s.Model = "coder"
	s.Endpoint = &runtime.Endpoint{BaseURL: "http://127.0.0.1:8080", Model: "qwen", ConfigDir: "/srv/it's", KeyFile: key}
	return f, s, shims
}

// pathLine is the pane line that puts dir first on PATH, whatever characters it has.
func pathLine(dir string) string {
	return "set -gx PATH '" + strings.ReplaceAll(dir, "'", `\'`) + "' $PATH"
}

// exportLine is the pane line that exports the endpoint's variables.
func exportLine(s runtime.RunSpec) string {
	var cmds []string
	for _, kv := range s.Endpoint.Env() {
		name, value, _ := strings.Cut(kv, "=")
		cmds = append(cmds, "set -gx "+name+" '"+strings.ReplaceAll(value, "'", `\'`)+"'")
	}
	return strings.Join(cmds, "; ")
}

// see SCENARIOS MC-18, MC-19
func TestStartEndpoint(t *testing.T) {
	t.Run("MC-18_the_pane_gets_the_wrapper_and_the_endpoint_before_claude_starts", func(t *testing.T) {
		f, s, shims := endpointFixture(t)
		s.SkillDir = "/srv/skills"
		f.setup()
		f.runner.Expect(hd("pane", "run", pane, pathLine(shims)), testutil.Reply{})
		f.runner.Expect(hd("pane", "run", pane, exportLine(s)), testutil.Reply{})
		f.runner.Expect(hd("agent", "start", agent, "--pane", pane, "--timeout", "120000", "--kind", "claude", "--",
			"--permission-mode", "default", "--strict-mcp-config", "--mcp-config", mcpFile,
			"--add-dir", s.SkillDir, "--plugin-dir", s.SkillDir+"/.claude", "--model", "qwen", "--name", session),
			testutil.Reply{})
		f.runner.Expect(promptArgv, testutil.Reply{})
		f.runner.Expect(getArgv, testutil.Reply{Stdout: working})
		f.runner.Expect(inputArgv, testutil.Reply{Stdout: sentBox})
		if _, _, err := f.start(t, s); err != nil {
			t.Fatalf("Start: %v", err)
		}
		shim, err := os.ReadFile(filepath.Join(shims, "claude"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(shim), endpointKey) {
			t.Error("the wrapper holds the key")
		}
		for _, c := range f.runner.Calls() {
			if strings.Contains(strings.Join(c.Argv, " "), endpointKey) {
				t.Errorf("a herdr argv holds the key: %q", c.Argv)
			}
		}
	})
	t.Run("MC-19_a_missing_key_file_calls_no_herdr", func(t *testing.T) {
		f, s, _ := endpointFixture(t)
		s.Endpoint.KeyFile += ".absent"
		_, _, err := f.start(t, s)
		if !errors.Is(err, runtime.ErrEndpointKey) {
			t.Fatalf("Start = %v, want ErrEndpointKey", err)
		}
		mustContain(t, err, s.Endpoint.KeyFile)
	})
	t.Run("MC-19_no_shim_directory_calls_no_herdr", func(t *testing.T) {
		_, s, _ := endpointFixture(t)
		_, _, err := newFixture(t).start(t, s)
		if !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Fatalf("Start = %v, want ErrInvalidSpec", err)
		}
		mustContain(t, err, "Config.ShimDir")
	})
	t.Run("MC-19_an_endpoint_on_a_remote_host_calls_no_herdr", func(t *testing.T) {
		f, s, _ := endpointFixture(t)
		s.Host = remoteHost
		_, _, err := f.start(t, s)
		if !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Fatalf("Start = %v, want ErrInvalidSpec", err)
		}
		mustContain(t, err, remoteHost)
	})
	t.Run("MC-19_an_unwritable_wrapper_stops_the_start", func(t *testing.T) {
		f, s, shims := endpointFixture(t)
		if err := os.WriteFile(filepath.Dir(shims), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		f.setup()
		f.runner.Expect(closeArgv, testutil.Reply{})
		_, _, err := f.start(t, s)
		if err == nil {
			t.Fatal("Start = nil, want the failed wrapper")
		}
		mustContain(t, err, shims)
	})
	t.Run("MC-19_a_wrapper_path_that_is_a_directory_stops_the_start", func(t *testing.T) {
		f, s, shims := endpointFixture(t)
		if err := os.MkdirAll(filepath.Join(shims, "claude"), 0o700); err != nil {
			t.Fatal(err)
		}
		f.setup()
		f.runner.Expect(closeArgv, testutil.Reply{})
		if _, _, err := f.start(t, s); err == nil {
			t.Fatal("Start = nil, want the failed wrapper")
		}
	})
	for _, tc := range []struct {
		name string
		// ok is how many pane lines pass before one is refused.
		ok int
	}{{"MC-19_a_refused_path_line", 0}, {"MC-19_a_refused_export", 1}} {
		t.Run(tc.name+"_stops_the_start", func(t *testing.T) {
			f, s, shims := endpointFixture(t)
			f.setup()
			lines := []string{pathLine(shims), exportLine(s)}
			for i, l := range lines[:tc.ok+1] {
				reply := testutil.Reply{}
				if i == tc.ok {
					reply = testutil.Reply{ExitCode: 1, Stderr: noSuchPane}
				}
				f.runner.Expect(hd("pane", "run", pane, l), reply)
			}
			f.runner.Expect(closeArgv, testutil.Reply{})
			_, _, err := f.start(t, s)
			mustContain(t, err, noSuchPane, pane)
		})
	}
}
