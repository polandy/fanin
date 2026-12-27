package runtime_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
)

const (
	endpointURL   = "http://127.0.0.1:8080"
	endpointModel = "qwen3-coder-30b"
	endpointDir   = "/srv/fanin/claude-local"
	endpointKey   = "sk-endpoint-0123456789"
	keyEmpty      = "empty"
)

// ownerVars send claude past the endpoint or carry the owner's credentials (read from claude 2.1.354).
var ownerVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_CUSTOM_HEADERS", "ANTHROPIC_UNIX_SOCKET", "CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_BEDROCK",
	"CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_USE_GATEWAY", "CLAUDE_CODE_USE_GATEWAY_AUTH", "CLAUDE_CODE_USE_MANTLE",
	"CLAUDE_CODE_USE_VERTEX",
}

func endpointWith(keyFile string) *runtime.Endpoint {
	return &runtime.Endpoint{BaseURL: endpointURL, Model: endpointModel, ConfigDir: endpointDir, KeyFile: keyFile}
}

// writeKey writes text as a key file and returns its path.
func writeKey(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// see SCENARIOS MC-18
func TestEndpointEnv(t *testing.T) {
	t.Run("MC-18_every_variable_but_the_key", func(t *testing.T) {
		want := []string{
			"ANTHROPIC_BASE_URL=" + endpointURL,
			"CLAUDE_CONFIG_DIR=" + endpointDir,
			"CLAUDE_CODE_ATTRIBUTION_HEADER=0",
			"FANIN_ENDPOINT_KEY_FILE=/srv/key",
			"ANTHROPIC_MODEL=" + endpointModel,
			"ANTHROPIC_DEFAULT_HAIKU_MODEL=" + endpointModel,
			"ANTHROPIC_DEFAULT_SONNET_MODEL=" + endpointModel,
			"ANTHROPIC_DEFAULT_OPUS_MODEL=" + endpointModel,
			"ANTHROPIC_DEFAULT_FABLE_MODEL=" + endpointModel,
			"CLAUDE_CODE_SUBAGENT_MODEL=" + endpointModel,
		}
		if diff := cmp.Diff(want, endpointWith("/srv/key").Env()); diff != "" {
			t.Errorf("Env (-want +got):\n%s", diff)
		}
	})
	t.Run("MC-20_no_endpoint_changes_nothing", func(t *testing.T) {
		var none *runtime.Endpoint
		argv := []string{"claude", "-p"}
		if diff := cmp.Diff(argv, none.Wrap(argv)); diff != "" || none.Env() != nil || none.Ready(true) != nil {
			t.Errorf("a nil endpoint wraps to %q with env %q and Ready %v", none.Wrap(argv), none.Env(), none.Ready(true))
		}
		s := runtime.RunSpec{Model: "sonnet"}
		if s.ModelArg() != "sonnet" || s.PermissionMode() != "auto" {
			t.Errorf("model %q, permission mode %q; want sonnet and auto", s.ModelArg(), s.PermissionMode())
		}
	})
	t.Run("MC-18_the_run_uses_the_endpoint_model_and_never_auto_mode", func(t *testing.T) {
		s := runtime.RunSpec{Model: "coder", Endpoint: endpointWith("")}
		if s.ModelArg() != endpointModel || s.PermissionMode() != "default" {
			t.Errorf("model %q, permission mode %q; want %s and default", s.ModelArg(), s.PermissionMode(), endpointModel)
		}
	})
}

// see SCENARIOS MC-18
func TestEndpointWrapperDropsTheOwnersAccount(t *testing.T) {
	script := strings.Join(endpointWith("").Wrap(nil), " ")
	for _, name := range ownerVars {
		t.Run("MC-18_"+name, func(t *testing.T) {
			for text, got := range map[string]string{"wrapper": script, "shim": runtime.EndpointShim} {
				unset := false
				for line := range strings.Lines(got) {
					f := strings.Fields(line[strings.LastIndex(line, "unset ")+1:])
					unset = unset || strings.Contains(line, "unset ") && slices.Contains(f, name)
				}
				if !unset {
					t.Errorf("the %s does not unset %s", text, name)
				}
			}
		})
	}
}

// see SCENARIOS MC-19
func TestEndpointReady(t *testing.T) {
	unreadable := writeKey(t, endpointKey)
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "absent")
	for _, tc := range []struct {
		name, file, want string
	}{
		{"MC-19_missing", missing, "no such file"},
		{"MC-19_unreadable", unreadable, "permission denied"},
		{"MC-19_a_directory", t.TempDir(), "not a regular file"},
		{"MC-19_empty", writeKey(t, ""), keyEmpty},
		{"MC-19_only_blanks", writeKey(t, " \t\r\n"), keyEmpty},
		{"MC-19_a_blank_first_line", writeKey(t, "\n"+endpointKey+"\n"), keyEmpty},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := endpointWith(tc.file).Ready(true)
			if !errors.Is(err, runtime.ErrEndpointKey) {
				t.Fatalf("Ready = %v, want ErrEndpointKey", err)
			}
			for _, part := range []string{tc.file, tc.want, "endpoint.key_file"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not name %q", err, part)
				}
			}
			if strings.Contains(err.Error(), endpointKey) {
				t.Errorf("error repeats the key: %q", err)
			}
		})
	}
	for _, text := range []string{endpointKey, endpointKey + "\n", endpointKey + "\r\n"} {
		if err := endpointWith(writeKey(t, text)).Ready(true); err != nil {
			t.Errorf("Ready with the key file %q = %v", text, err)
		}
	}
	t.Run("MC-19_a_server_without_a_key_needs_no_file", func(t *testing.T) {
		if err := endpointWith("").Ready(true); err != nil {
			t.Errorf("Ready = %v", err)
		}
	})
	t.Run("MC-19_a_remote_key_file_is_left_to_the_wrapper", func(t *testing.T) {
		if err := endpointWith(missing).Ready(false); err != nil {
			t.Errorf("Ready(remote) = %v", err)
		}
	})
	t.Run("MC-19_an_endpoint_of_another_host_starts_nothing_here", func(t *testing.T) {
		e := endpointWith(writeKey(t, endpointKey))
		e.Host = "worker-b"
		if err := e.Ready(true); !errors.Is(err, runtime.ErrInvalidSpec) || !strings.Contains(err.Error(), e.Host) {
			t.Errorf("Ready here = %v, want ErrInvalidSpec naming %s", err, e.Host)
		}
		if err := e.Ready(false); err != nil {
			t.Errorf("Ready on the host = %v", err)
		}
	})
	t.Run("MC-19_an_unnamed_alias_points_to_endpoint_models", func(t *testing.T) {
		e := endpointWith("")
		e.Model = ""
		if err := e.Ready(true); err == nil || !strings.Contains(err.Error(), "endpoint.models") {
			t.Errorf("Ready = %v, want the hint endpoint.models", err)
		}
	})
	for _, tc := range []struct {
		field string
		clear func(*runtime.Endpoint)
	}{
		{"BaseURL", func(e *runtime.Endpoint) { e.BaseURL = "" }},
		{"Model", func(e *runtime.Endpoint) { e.Model = "" }},
		{"ConfigDir", func(e *runtime.Endpoint) { e.ConfigDir = "" }},
	} {
		t.Run("MC-19_no_"+tc.field, func(t *testing.T) {
			e := endpointWith("")
			tc.clear(e)
			if err := e.Ready(false); !errors.Is(err, runtime.ErrInvalidSpec) || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("Ready = %v, want ErrInvalidSpec naming %s", err, tc.field)
			}
		})
	}
}
