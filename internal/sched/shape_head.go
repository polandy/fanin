package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// headClaim names why the PR may not be gated for run, or "" when its head may be adopted as the run's branch. A task that
// continues a branch or PR accepts only that one (SCENARIOS GH-15). foreign is set when the PR is not the task's own but
// its head is no other task's: the owner may adopt it (GH-64).
func (s *Scheduler) headClaim(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head string) (why string, foreign bool, err error) {
	ref := "#" + strconv.Itoa(pr)
	switch {
	case head == "" || head == p.Base:
		return fmt.Sprintf("%s heads the base branch %s; push a feature branch and open the PR from it", ref, p.Base),
			false, nil
	case task.PR != 0 && task.PR != pr:
		why, foreign = fmt.Sprintf("%s is not the task's PR #%d", ref, task.PR), true
	case task.Branch != "" && task.Branch != head:
		why, foreign = fmt.Sprintf("%s heads %s, not the task's branch %s", ref, head, task.Branch), true
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return "", false, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	for _, t := range tasks {
		if t.ID == run.TaskID || t.State.Terminal() {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return "", false, fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
		}
		if len(runs) == 0 {
			continue
		}
		last := runs[len(runs)-1]
		if last.Branch == head || (last.Result != nil && last.Result.Kind == model.ResultDonePR && last.Result.PR == pr) {
			return fmt.Sprintf("%s is claimed by task %s", ref, t.ID), false, nil
		}
	}
	return why, foreign, nil
}

// askForeignHead asks the owner to adopt the unclaimed head of pr or to close the PR; no retry gate can help (GH-64).
func (s *Scheduler) askForeignHead(ctx context.Context, p config.Project, run model.Run, pr int, head, why string) error {
	attrs := model.Attrs{model.AttrAdoptBranch: head, model.AttrAdoptPR: strconv.Itoa(pr)}
	return s.askOwnerAttrs(ctx, p, run, model.StopOther, attrs, fixedDetail(BlockedDetail+run.Worker.Agent+": "+why))
}
