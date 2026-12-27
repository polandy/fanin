package config

import (
	"errors"
	"strings"
	"testing"
)

// see SCENARIOS CH-118
func TestChainStack(t *testing.T) {
	t.Run("CH-118_chain_stack_defaults_to_false", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if mustProject(t, cfg, "alpha").Chain.Stack {
			t.Error("Chain.Stack = true, want false")
		}
	})
	t.Run("CH-118_chain_stack_true_is_refused_in_a_project", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "chain:\n  stack: true\n"}))
		if _, err := Load(dir); !errors.Is(err, ErrChainStack) || !strings.Contains(err.Error(), "hold") {
			t.Errorf("Load = %v, want ErrChainStack naming the missing hold-back", err)
		}
	})
	t.Run("CH-118_chain_stack_true_is_refused_under_defaults", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileFanin: faninYAML + "  chain:\n    stack: true\n"}))
		if _, err := Load(dir); !errors.Is(err, ErrChainStack) {
			t.Errorf("Load = %v, want ErrChainStack", err)
		}
	})
	t.Run("CH-118_an_unknown_chain_key_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "chain:\n  stacks: true\n"}))
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "stacks") {
			t.Errorf("Load = %v, want an error naming stacks", err)
		}
	})
}
