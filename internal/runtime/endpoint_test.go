package runtime_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

const (
	endpointURL   = "http://127.0.0.1:8080"
	endpointModel = "qwen3-coder-30b"
	endpointDir   = "/srv/fanin/claude-local"
	endpointKey   = "sk-endpoint-0123456789"
	keyEmpty      = "empty"
)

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
	t.Run("MC-25_no_endpoint_changes_nothing", func(t *testing.T) {
		var none *runtime.Endpoint
		argv := []string{"claude", "-p"}
		if diff := cmp.Diff(argv, none.Wrap(argv)); diff != "" || none.Env() != nil || none.Ready(true) != nil {
			t.Errorf("a nil endpoint wraps to %q with env %q and Ready %v", none.Wrap(argv), none.Env(), none.Ready(true))
		}
		s := runtime.RunSpec{Model: "sonnet"}
		if s.ModelArg() != "sonnet" || s.PermissionArg() != "auto" {
			t.Errorf("model %q, permission mode %q; want sonnet and auto", s.ModelArg(), s.PermissionArg())
		}
	})
	t.Run("MC-18_the_run_uses_the_endpoint_model_and_never_auto_mode", func(t *testing.T) {
		for _, mode := range []model.PermissionMode{"", model.PermissionAuto, model.PermissionDontAsk} {
			s := runtime.RunSpec{Model: "coder", Endpoint: endpointWith(""), PermissionMode: mode}
			if s.ModelArg() != endpointModel || s.PermissionArg() != "dontAsk" {
				t.Errorf("mode %q: model %q, permission mode %q; want %s and dontAsk", mode, s.ModelArg(), s.PermissionArg(),
					endpointModel)
			}
		}
	})
}

// see SCENARIOS MC-24
func TestEndpointReady(t *testing.T) {
	unreadable := writeKey(t, endpointKey)
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "absent")
	for _, tc := range []struct {
		name, file, want string
	}{
		{"MC-24_missing", missing, "no such file"},
		{"MC-24_unreadable", unreadable, "permission denied"},
		{"MC-24_a_directory", t.TempDir(), "not a regular file"},
		{"MC-24_empty", writeKey(t, ""), keyEmpty},
		{"MC-24_only_blanks", writeKey(t, " \t\r\n"), keyEmpty},
		{"MC-24_only_carriage_returns", writeKey(t, "\r\r\n"), keyEmpty},
		{"MC-24_only_a_form_feed", writeKey(t, "\f\n"), keyEmpty},
		{"MC-24_only_a_no_break_space", writeKey(t, "\u00a0\n"), keyEmpty},
		{"MC-24_only_a_zero_width_space", writeKey(t, "\u200b\n"), keyEmpty},
		{"MC-24_a_blank_first_line", writeKey(t, "\n"+endpointKey+"\n"), keyEmpty},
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
	t.Run("MC-24_a_server_without_a_key_needs_no_file", func(t *testing.T) {
		if err := endpointWith("").Ready(true); err != nil {
			t.Errorf("Ready = %v", err)
		}
	})
	t.Run("MC-24_a_remote_key_file_is_left_to_the_wrapper", func(t *testing.T) {
		if err := endpointWith(missing).Ready(false); err != nil {
			t.Errorf("Ready(remote) = %v", err)
		}
	})
	t.Run("MC-24_an_endpoint_of_another_host_starts_nothing_here", func(t *testing.T) {
		e := endpointWith(writeKey(t, endpointKey))
		e.Host = "worker-b"
		if err := e.Ready(true); !errors.Is(err, runtime.ErrInvalidSpec) || !strings.Contains(err.Error(), e.Host) {
			t.Errorf("Ready here = %v, want ErrInvalidSpec naming %s", err, e.Host)
		}
		if err := e.Ready(false); err != nil {
			t.Errorf("Ready on the host = %v", err)
		}
	})
	t.Run("MC-24_an_unnamed_alias_points_to_endpoint_models", func(t *testing.T) {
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
		t.Run("MC-24_no_"+tc.field, func(t *testing.T) {
			e := endpointWith("")
			tc.clear(e)
			if err := e.Ready(false); !errors.Is(err, runtime.ErrInvalidSpec) || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("Ready = %v, want ErrInvalidSpec naming %s", err, tc.field)
			}
		})
	}
}

// see SCENARIOS MC-21
func TestEndpointReadyChecksTheConfigDirectory(t *testing.T) {
	at := func(t *testing.T, name, text string) *runtime.Endpoint {
		t.Helper()
		e := endpointWith("")
		e.ConfigDir = t.TempDir()
		if err := os.WriteFile(filepath.Join(e.ConfigDir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return e
	}
	for _, name := range []string{"settings.json", ".claude.json", ".config.json"} {
		for what, text := range map[string]string{
			"a_token":            `{"env":{"ANTHROPIC_AUTH_TOKEN":"sk-planted"}}`,
			"a_base_url":         `{"env":{"ANTHROPIC_BASE_URL":"sk-planted"}}`,
			"a_provider":         `{"env":{"CLAUDE_CODE_USE_BEDROCK":"sk-planted"}}`,
			"an_extra_body":      `{"env":{"CLAUDE_CODE_EXTRA_BODY":"sk-planted"}}`,
			"a_login_token":      `{"env":{"CLAUDE_CODE_OAUTH_TOKEN":"sk-planted"}}`,
			"a_descriptor":       `{"env":{"CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR":"sk-planted"}}`,
			"a_helper":           `{"apiKeyHelper":"sk-planted"}`,
			"a_console_login":    `{"primaryApiKey":"sk-planted"}`,
			"a_colon_on_a_line":  "{\"apiKeyHelper\"\r\n\t:\"sk-planted\"}",
			"an_escaped_name":    `{"\u0061piKeyHelper":"sk-planted"}`,
			"a_name_after_other": `{"model":"x","env":{"A":"1","ANTHROPIC_API_KEY":"sk-planted"}}`,
		} {
			t.Run("MC-21_"+what+"_in_"+name, func(t *testing.T) {
				e := at(t, name, text)
				err := e.Ready(true)
				if !errors.Is(err, runtime.ErrEndpointConfig) || !strings.Contains(err.Error(), filepath.Join(e.ConfigDir, name)) {
					t.Fatalf("Ready = %v, want ErrEndpointConfig naming the file", err)
				}
				if strings.Contains(err.Error(), "sk-planted") {
					t.Errorf("error repeats the value: %q", err)
				}
				if err := e.Ready(false); err != nil {
					t.Errorf("Ready(remote) = %v, want the check left to the wrapper", err)
				}
			})
		}
	}
	for what, text := range map[string]string{
		"other_settings":   `{"env":{"FOO":"1","CLAUDE_CODE_EFFORT_LEVEL":"high"},"permissions":{"allow":["Bash(go test *)"]}}`,
		"a_name_as_a_text": `{"note":"set \"ANTHROPIC_API_KEY\": here","last":"apiKeyHelper","esc":"\u001b[0m"}`,
		"an_empty_file":    "",
	} {
		t.Run("MC-21_"+what+"_pass", func(t *testing.T) {
			if err := at(t, "settings.json", text).Ready(true); err != nil {
				t.Errorf("Ready = %v", err)
			}
		})
	}
	t.Run("MC-21_an_unreadable_file_is_refused", func(t *testing.T) {
		e := endpointWith("")
		e.ConfigDir = t.TempDir()
		if err := os.Mkdir(filepath.Join(e.ConfigDir, "settings.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := e.Ready(true); !errors.Is(err, runtime.ErrEndpointConfig) {
			t.Errorf("Ready = %v, want ErrEndpointConfig", err)
		}
	})
}

// see SCENARIOS MC-25, MC-22
func TestSkillArgs(t *testing.T) {
	const dir = "/srv/wt-skills"
	for _, tc := range []struct {
		name string
		spec runtime.RunSpec
		want []string
	}{
		{"MC-25_no_skills", runtime.RunSpec{Endpoint: endpointWith("")}, nil},
		{"MC-25_no_endpoint", runtime.RunSpec{SkillDir: dir}, []string{"--add-dir", dir}},
		{"MC-22_an_endpoint_run_gets_them_as_a_plugin", runtime.RunSpec{SkillDir: dir, Endpoint: endpointWith("")},
			[]string{"--add-dir", dir, "--plugin-dir", dir + "/.claude"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, tc.spec.SkillArgs()); diff != "" {
				t.Errorf("SkillArgs (-want +got):\n%s", diff)
			}
		})
	}
}
