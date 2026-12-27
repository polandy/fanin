package sched

import (
	"cmp"
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// The diagnosis run of a task whose fix rounds did not turn its PR green (SCENARIOS AW-39).
const (
	// DiagnosisAfterFixRounds is how many fix rounds a run gets before the next red starts the diagnosis run.
	DiagnosisAfterFixRounds = 2
	// DiagnosisDetail is the detail of the worker_nudged event that records a task's diagnosis run.
	DiagnosisDetail = "diagnosis"
	// DiagnosisNote is the open note the diagnosis run's handover carries.
	DiagnosisNote = "Two fix rounds did not turn the PR green. Find the root cause of the failure first, then fix " +
		"it for good; do not patch the symptom the last rounds chased."
)

// diagnosisTask is task asking for the project's upgrade model instead of its stored choice.
func diagnosisTask(task model.Task) model.Task {
	task.OwnerModel, task.ChosenModel, task.Upgrade = "", "", true
	return task
}

// upgradeDiffers reports whether p names an upgrade model for task's kind that the task does not already run.
func (s *Scheduler) upgradeDiffers(p config.Project, task model.Task) bool {
	up, wp := p.ModelRules.Upgrade, p
	wp.WorkerKind = cmp.Or(task.WorkerKind, p.WorkerKind)
	return up != "" && wp.WorkerKind != intake.KindOpencode && !s.d.Config.LeftWeakKind(wp) && task.ChosenModel != up
}

// diagnose hands the red run over to one fresh run on the upgrade model, once per task and only while the task has
// a run left and the upgrade model differs from the model it already runs; it reports whether it did.
func (s *Scheduler) diagnose(ctx context.Context, p config.Project, run model.Run, reason string) (bool, error) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if !s.upgradeDiffers(p, task) {
		return false, nil
	}
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if len(runs) >= p.Budgets.MaxRunsPerTask {
		return false, nil
	}
	done, err := s.nudgesOf(ctx, run.TaskID, prompt.Name(DiagnosisDetail))
	if err != nil || done > 0 {
		return false, err
	}
	wp := p
	wp.WorkerKind, wp.Model = cmp.Or(task.WorkerKind, p.WorkerKind), cmp.Or(task.ProjectModel, p.Model)
	if _, err := s.chooseModel(wp, diagnosisTask(task), ""); err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: no diagnosis run", "err", err)
		return false, nil
	}
	return true, s.handOverAs(ctx, p, run, fmt.Sprintf("diagnosis after %d fix rounds: %s",
		run.Budget.FixRounds, reason), model.RolloverDiagnosis, model.TaskPaused, true)
}
