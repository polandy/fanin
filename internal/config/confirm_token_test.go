package config

import (
	"errors"
	"strings"
	"testing"
)

// see SCENARIOS OA-71
func TestOwnerConfirmTokenEnv(t *testing.T) {
	t.Run("OA-71_absent_leaves_it_empty", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.OwnerConfirmTokenEnv != "" {
			t.Errorf("OwnerConfirmTokenEnv = %q, want empty", cfg.OwnerConfirmTokenEnv)
		}
	})
	t.Run("OA-71_a_distinct_variable_is_read_and_counts_as_a_secret", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "owner_confirm_token_env: FANIN_CONFIRM_TOKEN\n"}))
		if cfg.OwnerConfirmTokenEnv != "FANIN_CONFIRM_TOKEN" {
			t.Errorf("OwnerConfirmTokenEnv = %q, want FANIN_CONFIRM_TOKEN", cfg.OwnerConfirmTokenEnv)
		}
		found := false
		for _, n := range cfg.SecretEnvNames() {
			found = found || n == "FANIN_CONFIRM_TOKEN"
		}
		if !found {
			t.Errorf("SecretEnvNames = %q lacks FANIN_CONFIRM_TOKEN; child processes would inherit it", cfg.SecretEnvNames())
		}
	})
	t.Run("OA-71_the_owner_token_variable_is_refused", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "owner_confirm_token_env: FANIN_OWNER_TOKEN\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load = %v, want ErrInvalid", err)
		}
		for _, w := range []string{fileFanin, "/owner_confirm_token_env", ruleConfirmToken} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("error %q lacks %q", err, w)
			}
		}
	})
	t.Run("OA-71_the_queue_token_variable_is_refused", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML +
			"queue_token_env: FANIN_QUEUE_TOKEN\nowner_confirm_token_env: FANIN_QUEUE_TOKEN\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load = %v, want ErrInvalid", err)
		}
	})
	t.Run("OA-71_a_lower_case_name_is_refused_by_the_schema", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "owner_confirm_token_env: confirm\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("Load = %v, want ErrInvalid", err)
		}
	})
}
