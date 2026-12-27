package main

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

func TestBacklogPullsOf(t *testing.T) {
	cfg := config.Config{Projects: []config.Project{
		{Name: "pulling", BacklogPull: config.BacklogPullFixes},
		{Name: "parked", BacklogPull: config.BacklogPullOff},
	}}
	pulls := backlogPullsOf(cfg)
	fix := func(project, title string) model.Task {
		return model.Task{ID: "t1", Project: project, Title: title, Shape: model.ShapePR, State: model.TaskBacklog}
	}
	for _, tc := range []struct {
		name string
		task model.Task
		want bool
	}{
		{"CH-123 a parked fix of a pulling project", fix("pulling", "fix: a"), true},
		{"CH-123 a parked feature of a pulling project", fix("pulling", "feat: a"), false},
		{"CH-123 a parked fix of a project without the pull", fix("parked", "fix: a"), false},
		{"CH-123 a parked fix of a project that left the config", fix(projGone, "fix: a"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pulls(tc.task); got != tc.want {
				t.Errorf("backlogPullsOf(%s %q) = %t, want %t", tc.task.Project, tc.task.Title, got, tc.want)
			}
		})
	}
}
