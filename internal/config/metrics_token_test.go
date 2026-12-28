package config

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const metricsEnv = "FANIN_METRICS_TOKEN"

// see SCENARIOS OB-47: metrics_token_env is optional, a secret name of its own and kept until a restart.
func TestOB47MetricsTokenEnv(t *testing.T) {
	metricsLine := "metrics_token_env: " + metricsEnv + "\n"
	t.Run("OB-47_absent_leaves_it_empty", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		eff, err := cfg.Effective("beta", fakeSecrets{})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MetricsTokenEnv != "" || eff.Daemon.MetricsToken != (SecretRef{}) {
			t.Errorf("name %q, effective %+v, want both empty", cfg.MetricsTokenEnv, eff.Daemon.MetricsToken)
		}
	})
	t.Run("OB-47_a_distinct_variable_is_a_secret_shown_by_name", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + metricsLine}))
		if !slices.Contains(cfg.SecretEnvNames(), metricsEnv) {
			t.Errorf("SecretEnvNames = %q lacks %s; child processes would inherit it", cfg.SecretEnvNames(), metricsEnv)
		}
		eff, err := cfg.Effective("beta", fakeSecrets{})
		if err != nil {
			t.Fatal(err)
		}
		if eff.Daemon.MetricsToken != (SecretRef{Env: metricsEnv, Set: true}) {
			t.Errorf("effective metrics token = %+v, want %s set", eff.Daemon.MetricsToken, metricsEnv)
		}
	})
	t.Run("OB-47_a_reload_keeps_the_old_name", func(t *testing.T) {
		old, _ := mustLoad(t, baseTree())
		next, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + metricsLine}))
		if got := KeepRestartOnly(next, old).MetricsTokenEnv; got != "" {
			t.Errorf("MetricsTokenEnv after a reload = %q, want the old empty name", got)
		}
	})
	for name, yaml := range map[string]string{
		"owner":   "metrics_token_env: FANIN_OWNER_TOKEN\n",
		"queue":   metricsLine + "queue_token_env: " + metricsEnv + "\n",
		"confirm": metricsLine + "owner_confirm_token_env: " + metricsEnv + "\n",
	} {
		t.Run("OB-47_the_"+name+"_token_variable_is_refused", func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yaml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range []string{fileFanin, "/metrics_token_env", ruleMetricsToken} {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
	t.Run("OB-47_a_lower_case_name_is_refused_by_the_schema", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "metrics_token_env: metrics\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("Load = %v, want ErrInvalid", err)
		}
	})
}
