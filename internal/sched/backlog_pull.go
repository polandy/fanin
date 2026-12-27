package sched

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

const (
	// BacklogPulledLog is logged for each backlog task fanin queued for a free slot (SCENARIOS CH-120).
	BacklogPulledLog = "sched: a slot is free, pulled a parked fix from the backlog"
	// BacklogPullUnread is logged when a read of the backlog pull failed; nothing is pulled (SCENARIOS CH-123).
	BacklogPullUnread = "sched: backlog pull skipped, nothing is pulled"
	// BacklogPullFailed is logged when the move to queued failed; the task stays in the backlog (SCENARIOS CH-123).
	BacklogPullFailed = "sched: backlog pull failed, the task stays in the backlog"
	// pullTitlePrefix is the heading mark a task title may carry in front of its type.
	pullTitlePrefix = "# "
)

// pullTitle matches a title of the Conventional Commit type fix or perf, with or without a scope (SCENARIOS CH-121).
var pullTitle = regexp.MustCompile(`^(fix|perf)(\([^)]+\))?: \S`)

// pullQuota is the quota answer the pull needs from the scheduler; a host without it pulls nothing.
type pullQuota interface {
	pullRunway(ctx context.Context, p config.Project, task model.Task) (bool, error)
}

// pullView is a host whose project view is v.
type pullView struct {
	admissionHost
	v projectView
}

func (h pullView) view(context.Context, config.Project) (projectView, error) { return h.v, nil }

// pickOrPull is pickInOrder for fill: when no queued task takes the free slot of l, it pulls one parked fix from the
// backlog and picks once more (SCENARIOS CH-120).
func (s *Admission) pickOrPull(ctx context.Context, p config.Project, next pickFunc, l load) (model.Task, bool, error) {
	task, ok, err := s.pickInOrder(ctx, p, next)
	if err != nil || ok || !s.pullBacklog(ctx, p, l) {
		return task, ok, err
	}
	return s.pickInOrder(ctx, p, next)
}

// pullBacklog queues the one parked fix of p that could start now in the free ordinary slot of l, which no queued
// task can take, and reports whether it queued one; the pick that follows starts it (SCENARIOS CH-120).
func (s *Admission) pullBacklog(ctx context.Context, p config.Project, l load) bool {
	if p.BacklogPull != config.BacklogPullFixes || l.free(p.MaxParallel) == 0 {
		return false
	}
	log := s.logFor(p.Name, "", "")
	id, err := s.pullable(ctx, p)
	if err != nil {
		log.WarnContext(ctx, BacklogPullUnread, "err", err)
		return false
	}
	if id == "" {
		return false
	}
	moved, err := s.d.Store.PullBacklog(ctx, id, PullsTask)
	if err != nil {
		log.WarnContext(ctx, BacklogPullFailed, "task_id", id, "err", err)
		return false
	}
	if moved {
		log.InfoContext(ctx, BacklogPulledLog, "task_id", id)
	}
	return moved
}

// pullable returns the parked fix of p the pick would start first if it were queued, "" when none could start now
// (SCENARIOS CH-122). It asks the pick itself over a view in which the parked fixes are queued.
func (s *Admission) pullable(ctx context.Context, p config.Project) (model.TaskID, error) {
	parked, err := s.d.Store.Backlog(ctx, p.Name)
	if err != nil {
		return "", err
	}
	fixes := map[model.TaskID]bool{}
	for _, t := range parked {
		if PullsTask(t) {
			fixes[t.ID] = true
		}
	}
	if len(fixes) == 0 {
		return "", nil
	}
	for _, held := range []func(context.Context, string) (bool, error){s.d.Store.MilestoneOpen, s.d.Store.Paused,
		s.d.Store.PulledWaiting} {
		if on, err := held(ctx, p.Name); err != nil || on {
			return "", err
		}
	}
	v, err := s.host.view(ctx, p)
	if err != nil {
		return "", err
	}
	probe, deps := *s, *s.d
	deps.Owner = nil // the probe asks the owner nothing about a parked task
	probe.d, probe.host = &deps, pullView{admissionHost: s.host, v: queuedView(v, fixes)}
	task, ok, err := probe.nextTask(ctx, p)
	if err != nil || !ok || !fixes[task.ID] {
		return "", err
	}
	quota, ok := s.host.(pullQuota)
	if !ok {
		return "", nil
	}
	if room, err := quota.pullRunway(ctx, p, task); err != nil || !room {
		return "", err
	}
	return task.ID, nil
}

// PullsTask reports whether backlog task t is a fix the pull may queue: a PR task of type fix or perf that is no
// learn task and belongs to no milestone (SCENARIOS CH-121).
func PullsTask(t model.Task) bool {
	return t.State == model.TaskBacklog && t.Shape == model.ShapePR && t.Milestone == "" &&
		!slices.Contains(t.Labels, model.LabelLearn) && pullTitle.MatchString(strings.TrimPrefix(t.Title, pullTitlePrefix))
}

// queuedView is v with the tasks of fixes queued; v itself is not changed.
func queuedView(v projectView, fixes map[model.TaskID]bool) projectView {
	tasks := slices.Clone(v.tasks)
	for i := range tasks {
		if fixes[tasks[i].ID] && tasks[i].State == model.TaskBacklog {
			tasks[i].State = model.TaskQueued
		}
	}
	return projectView{tasks: tasks, runs: v.runs}
}

// pullRunway reports whether the plan quota has room for a first run of task by the quota gate's rule (SCENARIOS QD-5).
// Unlike the gate it plans no wait, moves to no fallback and records nothing on the task.
func (s *Scheduler) pullRunway(ctx context.Context, p config.Project, task model.Task) (bool, error) {
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	if s.d.Config.WorkerKinds[kind].Usage == nil {
		return true, nil
	}
	wp := p
	wp.WorkerKind, wp.Model = kind, cmp.Or(task.ProjectModel, p.Model)
	mdl, chosen := s.gateModel(wp, task)
	if !chosen {
		return false, nil
	}
	task.ID = "" // a warning of the reading is the project's, not the parked task's
	v, ok, err := s.runway(ctx, p, task, kind, mdl)
	if err != nil {
		return false, fmt.Errorf("sched: read the quota of %s for the backlog pull: %w", p.Name, err)
	}
	return ok && v.ok, nil
}
