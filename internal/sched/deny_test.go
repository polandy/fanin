package sched

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

func readJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

// TestWorkerCannotApproveItself covers SP-13.
func TestWorkerCannotApproveItself(t *testing.T) {
	run := model.Run{ID: "d1-run-1", Token: testToken}
	paths, err := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL}.Prepare(t.Context(), config.Project{}, run, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("SP-13_AU-24_claude_settings_deny_each_approval_command", func(t *testing.T) {
		var got struct {
			Permissions struct {
				Deny []string `json:"deny"`
			} `json:"permissions"`
		}
		readJSONFile(t, paths.Settings, &got)
		for _, want := range []string{
			"Bash(fanin answer *)", "Bash(fanin task *)", "Bash(gh pr merge *)", "Bash(gh api *statuses*)",
			"mcp__fanin-owner__fanin_answer", "Bash(fanin autonomy *)", "Bash(fanin away *)",
		} {
			if !slices.Contains(got.Permissions.Deny, want) {
				t.Errorf("SP-13: settings deny = %q, want it to hold %q", got.Permissions.Deny, want)
			}
		}
	})

	t.Run("GD-3_claude_settings_deny_force_push_rebase_base_push_and_release_files", func(t *testing.T) {
		var got struct {
			Permissions struct {
				Deny []string `json:"deny"`
			} `json:"permissions"`
		}
		readJSONFile(t, paths.Settings, &got)
		for _, want := range []string{"Bash(git push *--force)", "Bash(git push *--force *)", "Bash(git push *-f *)",
			"Bash(git push * main)", "Bash(git push *:master)", "Edit(**/CHANGELOG*)",
			"Edit(**/.release-please-manifest.json)", "Edit(**/package-lock.json)"} {
			if !slices.Contains(got.Permissions.Deny, want) {
				t.Errorf("GD-3: settings deny = %q, want it to hold %q", got.Permissions.Deny, want)
			}
		}
		for _, bad := range []string{"Bash(git rebase*)", "Bash(git push *--force*)"} {
			if slices.Contains(got.Permissions.Deny, bad) {
				t.Errorf("GD-6: settings deny holds %q, want rebase and --force-with-lease left to the guard", bad)
			}
		}
	})

	t.Run("SP-13_AU-24_opencode_config_denies_each_approval_command", func(t *testing.T) {
		var got struct {
			Permission struct {
				Bash map[string]string `json:"bash"`
			} `json:"permission"`
		}
		readJSONFile(t, paths.OpencodeConfig, &got)
		for _, want := range []string{"fanin answer*", "fanin task*", "gh pr merge*", "gh api *statuses*", "fanin autonomy*",
			"fanin away*"} {
			if got.Permission.Bash[want] != "deny" {
				t.Errorf("SP-13: opencode bash permission %q = %q, want deny", want, got.Permission.Bash[want])
			}
		}
	})

	t.Run("SP-13_worker_env_carries_no_status_credential", func(t *testing.T) {
		var cfg faninmcp.MCPConfig
		readJSONFile(t, paths.MCPConfig, &cfg)
		env := cfg.Servers[MCPServerName].Env
		want := []string{faninmcp.EnvRunID, faninmcp.EnvRunToken, faninmcp.EnvURL}
		var keys []string
		for k := range env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, want) {
			t.Errorf("SP-13: worker env keys = %v, want only %v", keys, want)
		}
		for _, k := range keys {
			if k == faninmcp.EnvRunToken {
				continue
			}
			if strings.Contains(strings.ToLower(k), "token") || strings.Contains(strings.ToLower(k), "secret") {
				t.Errorf("SP-13: worker env key %s looks like a credential", k)
			}
		}
	})
}
