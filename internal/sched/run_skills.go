package sched

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/skills"
)

// verifySkills are the skills a task's labels call for: create (verify and formal) for verify-init, maintain for
// verify-maintain, none otherwise.
func verifySkills(task model.Task) []string {
	switch {
	case slices.Contains(task.Labels, model.LabelVerifyInit):
		return []string{skills.CreateVerify, skills.CreateFormalVerification}
	case slices.Contains(task.Labels, model.LabelVerifyMaintain):
		return []string{skills.MaintainVerify}
	}
	return nil
}

// provisionSkills writes the verify skill a task's labels call for beside its worktree and returns that directory, or
// "" when no skill is called for (SCENARIOS VF-24, VF-27).
func (s *Scheduler) provisionSkills(ctx context.Context, task model.Task, spec runtime.RunSpec) (string, error) {
	names := verifySkills(task)
	if len(names) == 0 {
		return "", nil
	}
	if s.d.Skills == nil {
		return "", fmt.Errorf("%w: task %s needs %v in %s; wire Deps.Skills", ErrNoSkills, task.ID, names, spec.Worktree)
	}
	dir, err := s.d.Skills.Provision(ctx, spec.Worktree, names...)
	if err != nil {
		return "", fmt.Errorf("sched: provision %v for task %s: %w", names, task.ID, err)
	}
	return dir, nil
}

// removeLegacySkills clears fanin's old in-worktree skill copies from a run's worktree; a failure is logged and the
// run starts anyway (SCENARIOS VF-58).
func (s *Scheduler) removeLegacySkills(ctx context.Context, log *slog.Logger, spec runtime.RunSpec) {
	if s.d.Legacy == nil || spec.Branch == "" {
		return
	}
	if err := s.d.Legacy.RemoveLegacy(ctx, log, spec.Worktree); err != nil {
		log.WarnContext(ctx, "sched: legacy skill cleanup failed; the run starts anyway", "worktree", spec.Worktree,
			"error", err)
	}
}
