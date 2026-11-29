package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const rolesBlock = "roles:\n  picker: {model: sonnet}\n  worker: {model: opus}\n  reviewer: {model: opus}\n"

// TestRoles covers SCENARIOS RL-1: a roles block names the model of each role per project and wins over the plain
// keys; without it every role keeps today's choice; a model the kind does not take is a config error.
func TestRoles(t *testing.T) {
	t.Run("RL-1_defaults_are_todays_choice", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		alpha, _ := cfg.Project("alpha")
		got, err := cfg.RoleModels(alpha)
		want := RoleModels{Picker: modelHaiku, Worker: modelSonnet, Reviewer: modelSonnet}
		if err != nil || cmp.Diff(want, got) != "" {
			t.Errorf("RoleModels = %+v, %v; want %+v", got, err, want)
		}
	})
	t.Run("RL-1_roles_win_over_plain_keys", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "model: haiku\nreview_model: haiku\n" + rolesBlock}))
		alpha, _ := cfg.Project("alpha")
		got, err := cfg.RoleModels(alpha)
		want := RoleModels{Picker: modelSonnet, Worker: modelOpus, Reviewer: modelOpus}
		if err != nil || cmp.Diff(want, got) != "" {
			t.Errorf("RoleModels = %+v, %v; want %+v", got, err, want)
		}
		if alpha.Model != modelOpus || alpha.ReviewModel != modelOpus || alpha.Roles.Picker.Model != modelSonnet {
			t.Errorf("project = model %q review_model %q picker role %q", alpha.Model, alpha.ReviewModel, alpha.Roles.Picker.Model)
		}
	})
	t.Run("RL-1_opencode_worker_takes_no_model", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		beta, _ := cfg.Project("beta")
		got, err := cfg.RoleModels(beta)
		if err != nil || got.Worker != "" {
			t.Errorf("RoleModels worker = %q, %v; want none", got.Worker, err)
		}
	})
	for _, tc := range []struct{ name, role, ptr string }{
		{"RL-1_unknown_worker_model", "roles:\n  worker: {model: gpt}\n", "/roles/worker/model"},
		{"RL-1_unknown_picker_model", "roles:\n  picker: {model: opus}\n", "/roles/picker/model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.role})))
			if err == nil || !strings.Contains(err.Error(), tc.ptr) {
				t.Errorf("Load = %v, want an error naming %s", err, tc.ptr)
			}
		})
	}
	t.Run("RL-1_unknown_role_key", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "roles:\n  planner: {model: opus}\n"})))
		if err == nil {
			t.Fatal("Load accepted an unknown role")
		}
		if errors.Is(err, ErrModel) {
			t.Errorf("err = %v, want a schema error", err)
		}
	})
}
