package main

import (
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
)

// backlogPullsOf answers whether the backlog pull of the task's project may queue it, for fanin why (SCENARIOS CH-123).
func backlogPullsOf(src config.Source) func(model.Task) bool {
	return func(t model.Task) bool {
		p, ok := src.Current().Project(t.Project)
		return ok && p.BacklogPull == config.BacklogPullFixes && sched.PullsTask(t)
	}
}
