package sched

import (
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// chooseModel applies the project's model rules to task; a choice stored on the task is kept (MC-1, MC-5).
func (s *Scheduler) chooseModel(p config.Project, task model.Task, picked string) (config.ModelChoice, error) {
	owner := task.OwnerModel
	if task.ChosenModel != "" {
		owner = task.ChosenModel
	}
	got, err := s.d.Config.ChooseModel(p, config.ModelFacts{Shape: string(task.Shape), Owner: owner, Picked: picked,
		Upgrade: task.Upgrade, Labels: task.Labels, Paths: task.AllowedPaths})
	if err == nil && task.ChosenModel != "" {
		got.Rule = task.ModelRule
	}
	return got, err
}
