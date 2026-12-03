package sched

import (
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// TestSettingsAllowlist covers PM-2.
func TestSettingsAllowlist(t *testing.T) {
	run := model.Run{ID: "d1-run-1", Token: testToken}
	p := config.Project{Permissions: config.Permissions{Allow: []string{"Read", "Bash(git status*)"}}}
	paths, err := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL}.Prepare(t.Context(), p, run)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Permissions struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	readJSONFile(t, paths.Settings, &got)
	t.Run("PM-2_settings_allow_is_the_project_allowlist", func(t *testing.T) {
		if want := []string{"Read", "Bash(git status*)"}; !slices.Equal(got.Permissions.Allow, want) {
			t.Errorf("settings allow = %q, want %q", got.Permissions.Allow, want)
		}
		if len(got.Permissions.Deny) == 0 {
			t.Error("settings lost its deny rules")
		}
	})
	t.Run("PM-2_permission_request_hook_sends_the_permission_signal", func(t *testing.T) {
		groups := got.Hooks["PermissionRequest"]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Fatalf("PermissionRequest hooks = %+v, want one command", groups)
		}
		cmd := groups[0].Hooks[0]
		if want := "'fanin' worker-hook permission '" + paths.MCPConfig + "'"; cmd.Command != want {
			t.Errorf("command = %q, want %q", cmd.Command, want)
		}
		if cmd.Timeout < 3600 {
			t.Errorf("timeout = %ds, want the hook to outlast an owner's answer", cmd.Timeout)
		}
	})
	t.Run("PM-2_no_allowlist_writes_an_empty_list", func(t *testing.T) {
		paths, err := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL}.Prepare(t.Context(), config.Project{}, run)
		if err != nil {
			t.Fatal(err)
		}
		var none struct {
			Permissions struct {
				Allow []string `json:"allow"`
			} `json:"permissions"`
		}
		readJSONFile(t, paths.Settings, &none)
		if len(none.Permissions.Allow) != 0 {
			t.Errorf("allow = %q, want none", none.Permissions.Allow)
		}
	})
}

// testDaemonURL is a daemon address no test dials.
const testDaemonURL = "http://127.0.0.1:7"
