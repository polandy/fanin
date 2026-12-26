package config

import (
	"strings"
	"testing"
)

// see SCENARIOS CH-117
func TestChainStack(t *testing.T) {
	t.Run("CH-117_chain_stack_defaults_to_false", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if mustProject(t, cfg, "alpha").Chain.Stack {
			t.Error("Chain.Stack = true, want false")
		}
	})
	t.Run("CH-117_chain_stack_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "chain:\n  stack: true\n"}))
		if !mustProject(t, cfg, "alpha").Chain.Stack {
			t.Error("Chain.Stack = false, want true")
		}
	})
	t.Run("CH-117_an_unknown_chain_key_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "chain:\n  stacks: true\n"}))
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "stacks") {
			t.Errorf("Load = %v, want an error naming stacks", err)
		}
	})
}
