package config

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func TestScopeMode(t *testing.T) {
	load := func(t *testing.T, mode string) Project {
		t.Helper()
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + mode}))
		return mustProject(t, cfg, projAlpha)
	}
	t.Run("SC-57_scope_mode_defaults_to_enforce", func(t *testing.T) {
		p := load(t, "")
		if p.ScopeMode != ScopeEnforce || p.ScopeAdvises(model.Task{}) {
			t.Errorf("ScopeMode = %q, advises %t; want %q and false", p.ScopeMode, p.ScopeAdvises(model.Task{}), ScopeEnforce)
		}
	})
	t.Run("SC-57_scope_mode_advise_is_read_from_the_project", func(t *testing.T) {
		if p := load(t, "scope_mode: advise\n"); !p.ScopeAdvises(model.Task{ID: "t1", Project: projAlpha}) {
			t.Errorf("ScopeMode = %q, want the paths to be a hint", p.ScopeMode)
		}
	})
	t.Run("SC-57_an_unknown_scope_mode_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "scope_mode: off\n"}))
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "scope_mode") {
			t.Errorf("Load = %v, want an error naming scope_mode", err)
		}
	})
	t.Run("SC-60_scope_mode_is_live", func(t *testing.T) {
		if got := projectClasses["scope_mode"]; got != ClassLive {
			t.Errorf("class = %v, want %v", got, ClassLive)
		}
	})
	t.Run("SC-61_learn_and_webhook_tasks_keep_the_fence", func(t *testing.T) {
		p := load(t, "scope_mode: advise\n")
		for _, task := range []model.Task{{ID: "t1", Project: projAlpha, Labels: []string{model.LabelLearn}},
			{ID: "t1", Project: projAlpha, Labels: []string{model.LabelWebhook}},
			{ID: "alpha-issue-7", Project: projAlpha}, {ID: "alpha-alert-0a1b", Project: projAlpha}} {
			if p.ScopeAdvises(task) {
				t.Errorf("task %+v: the paths are a hint, want a fence", task)
			}
		}
	})
}
