package sched

import (
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/allowrule"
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
		if want := append(slices.Clone(ScratchAllow), "Read", "Bash(git status*)"); !slices.Equal(got.Permissions.Allow, want) {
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
	t.Run("PM-2_no_allowlist_writes_only_the_scratch_entries", func(t *testing.T) {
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
		if !slices.Equal(none.Permissions.Allow, ScratchAllow) {
			t.Errorf("allow = %q, want only the scratch entries %q", none.Permissions.Allow, ScratchAllow)
		}
	})
}

// TestScratchAllow covers PM-7: the scratch entries approve the narrow safe forms and nothing destructive.
func TestScratchAllow(t *testing.T) {
	const scratch = "/tmp/claude-1026/-srv-x/s1/scratchpad"
	match := func(cmd string) bool {
		for _, e := range ScratchAllow {
			r, err := allowrule.Parse(e)
			if err != nil {
				t.Fatalf("scratch entry %q does not parse: %v", e, err)
			}
			if r.Match("Bash", cmd) {
				return true
			}
		}
		return false
	}
	for _, tc := range []struct {
		name, cmd string
		want      bool
	}{
		{"PM-7_mktemp_in_scratch_is_allowed", "mktemp -d -p " + scratch, true},
		{"PM-7_unzip_into_scratch_is_allowed", "unzip -q -d " + scratch + "/x.abc trace.zip", true},
		{"PM-7_rm_rf_outside_scratch_is_not_allowed", "rm -rf /srv/data", false},
		{"PM-7_rm_rf_in_scratch_is_not_allowed", "rm -rf " + scratch + "/x", false},
		{"PM-7_rm_chained_with_unzip_is_not_allowed", "rm -rf " + scratch + "/x && unzip -d " + scratch + "/x t.zip", false},
		{"PM-7_unzip_outside_scratch_is_not_allowed", "unzip -q -d /srv/keys k.zip", false},
		{"PM-7_unzip_traversal_out_of_scratch_is_not_allowed", "unzip -q -d " + scratch + "/../../../etc k.zip", false},
		{"PM-7_unzip_chained_is_not_allowed", "unzip -q -d " + scratch + "/x t.zip; rm -rf /", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := match(tc.cmd); got != tc.want {
				t.Errorf("scratch allow matches %q = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

// testDaemonURL is a daemon address no test dials.
const testDaemonURL = "http://127.0.0.1:7"
