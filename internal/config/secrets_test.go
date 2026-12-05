package config_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/config"
)

const giteaEnv = "GITEA_TOKEN"

func TestSecretEnvNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.Config
		want []string
	}{
		{name: "SP-25_every_env_name_that_holds_a_secret_once", cfg: config.Config{
			OwnerTokenEnv: "FANIN_OWNER_TOKEN",
			Notify:        config.Notify{WebhookHeaderEnv: "HOOK_HEADER", NtfyTokenEnv: "NTFY_TOKEN"},
			Forges: map[string]config.Forge{"gh": {TokenEnv: "GH_TOKEN"}, "tea": {TokenEnv: giteaEnv},
				"tea2": {TokenEnv: giteaEnv}},
			Triggers: config.Triggers{Webhooks: map[string]config.Webhook{"w": {SecretEnv: "HOOK_SECRET"}}},
		}, want: []string{"FANIN_OWNER_TOKEN", "GH_TOKEN", giteaEnv, "HOOK_HEADER", "HOOK_SECRET", "NTFY_TOKEN"}},
		{name: "SP-25_empty_names_add_nothing", cfg: config.Config{
			Forges:   map[string]config.Forge{"gh": {TokenEnv: ""}},
			Triggers: config.Triggers{Webhooks: map[string]config.Webhook{"w": {}}},
		}, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, tc.cfg.SecretEnvNames()); diff != "" {
				t.Errorf("SecretEnvNames (-want +got):\n%s", diff)
			}
		})
	}
}
