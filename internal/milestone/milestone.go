// Package milestone runs a project's increments: a goal, a bounded set of tasks, an acceptance test and a release,
// with the owner's go at the start and at the acceptance (see docs/dev/spec/milestone.md, SCENARIOS MS-1 to MS-14).
package milestone

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// The option labels of the two milestone questions (SCENARIOS MS-3, MS-7).
const (
	AnswerStart   = "start"
	AnswerHold    = "hold"
	AnswerApprove = "approve"
	AnswerChanges = "request changes"
)

// ThroughputDays is the window, in days, of done tasks the forecast reads (SCENARIOS MS-12).
const ThroughputDays = 14

var (
	// ErrNotEnabled is a milestone command on a project without a milestones block.
	ErrNotEnabled = errors.New("milestone: project has no milestones block")
	// ErrRefused is a milestone command that breaks a rule; nothing was written.
	ErrRefused = errors.New("milestone: refused")
)

// Service runs the milestone commands and the advancer against the store.
type Service struct {
	cfg   config.Source
	st    *store.Store
	own   *owner.Service
	clock clock.Clock
}

// New returns the milestone service; own notifies the owner of the questions it asks.
func New(cfg config.Source, st *store.Store, own *owner.Service, clk clock.Clock) *Service {
	return &Service{cfg: cfg, st: st, own: own, clock: clk}
}

// View is a milestone with its progress and forecast (SCENARIOS MS-14).
type View struct {
	Milestone model.Milestone
	Progress  model.MilestoneProgress
}

func refusef(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// enabled returns project's config, or ErrNotEnabled when it has no milestones block.
func enabled(cfg config.Config, project string) (config.Project, error) {
	p, ok := cfg.Project(project)
	if !ok {
		return config.Project{}, fmt.Errorf("%w: project %q is not configured; configured: %s", ErrRefused, project,
			strings.Join(cfg.ProjectNames(), ", "))
	}
	if p.Milestones == nil {
		return p, fmt.Errorf("%w: project %q; add a milestones block with acceptance to its project file",
			ErrNotEnabled, project)
	}
	return p, nil
}

// Add files a planned milestone with title and goal on project (SCENARIOS MS-1).
func (s *Service) Add(ctx context.Context, project, title, goal string) (model.Milestone, error) {
	title, goal = strings.TrimSpace(title), strings.TrimSpace(goal)
	if _, err := enabled(s.cfg.Current(), project); err != nil {
		return model.Milestone{}, err
	}
	if title == "" || goal == "" {
		return model.Milestone{}, refusef("milestone without a title or a goal; give both, the goal as one paragraph")
	}
	var m model.Milestone
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		m, err = tx.CreateMilestone(ctx, model.Milestone{Project: project, Title: title, Goal: goal})
		return err
	})
	if err != nil {
		return model.Milestone{}, fmt.Errorf("milestone: add to project %q: %w", project, err)
	}
	return m, nil
}

// List returns the milestones of project, or of every project when project is "", with their progress.
func (s *Service) List(ctx context.Context, project string) ([]View, error) {
	ms, err := s.st.Milestones(ctx, project)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(ms))
	rates := map[string]float64{}
	for _, m := range ms {
		tasks, err := s.st.MilestoneTasks(ctx, m.ID)
		if err != nil {
			return nil, err
		}
		rate, ok := rates[m.Project]
		if !ok {
			if rate, err = s.Throughput(ctx, m.Project); err != nil {
				return nil, err
			}
			rates[m.Project] = rate
		}
		out = append(out, View{Milestone: m, Progress: model.Progress(tasks).Forecast(rate)})
	}
	return out, nil
}

// Show returns milestone id with its progress and every task of it.
func (s *Service) Show(ctx context.Context, id model.MilestoneID) (View, []model.Task, error) {
	m, err := s.st.Milestone(ctx, id)
	if err != nil {
		return View{}, nil, err
	}
	tasks, err := s.st.MilestoneTasks(ctx, id)
	if err != nil {
		return View{}, nil, err
	}
	rate, err := s.Throughput(ctx, m.Project)
	if err != nil {
		return View{}, nil, err
	}
	return View{Milestone: m, Progress: model.Progress(tasks).Forecast(rate)}, tasks, nil
}

// Throughput is project's size points done per day over the last ThroughputDays: merged PR tasks, no milestone
// task of fanin's own (SCENARIOS MS-12).
func (s *Service) Throughput(ctx context.Context, project string) (float64, error) {
	tasks, err := s.st.ProjectTasks(ctx, project)
	if err != nil {
		return 0, err
	}
	return s.throughput(tasks), nil
}

// throughput is Throughput over tasks, every task of one project.
func (s *Service) throughput(tasks []model.Task) float64 {
	since := s.clock.Now().Add(-ThroughputDays * 24 * time.Hour)
	points := 0
	for _, t := range tasks {
		if t.State == model.TaskDone && t.Shape == model.ShapePR && model.MilestoneRole(t) == "" &&
			!t.UpdatedAt.Before(since) {
			points += t.Size.Points()
		}
	}
	return float64(points) / ThroughputDays
}

// Move puts task id into milestone to, or out of its milestone when to is "", and sets its size unless size is ""
// (SCENARIOS MS-4, MS-12).
func (s *Service) Move(ctx context.Context, id model.TaskID, to *model.MilestoneID, size model.Size) error {
	if to == nil && size == "" {
		return refusef("task %s: nothing to change; give a milestone, none or a size", id)
	}
	var pending owner.Pending
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		pending = owner.Pending{}
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		if model.MilestoneRole(task) != "" {
			return refusef("task %s is fanin's own %s task; it stays with its milestone", id, model.MilestoneRole(task))
		}
		if to != nil {
			if pending, err = s.moveTx(ctx, tx, task, *to); err != nil {
				return err
			}
		}
		if size != "" {
			if _, err := model.ParseSize(string(size)); err != nil {
				return fmt.Errorf("%w: task %s: %w", ErrRefused, id, err)
			}
			return tx.SetTaskSize(ctx, id, size)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("milestone: move task %q: %w", id, err)
	}
	s.own.Notify(ctx, pending)
	return nil
}

func (s *Service) moveTx(ctx context.Context, tx *store.Tx, task model.Task, to model.MilestoneID) (owner.Pending,
	error) {
	if task.State.Terminal() {
		return owner.Pending{}, refusef("task %s is %s; only an open task moves", task.ID, task.State)
	}
	if to == "" {
		return owner.Pending{}, tx.SetTaskMilestone(ctx, task.ID, "")
	}
	if _, err := enabled(s.cfg.Current(), task.Project); err != nil {
		return owner.Pending{}, err
	}
	m, err := joinable(ctx, tx, task.Project, to)
	if err != nil {
		return owner.Pending{}, err
	}
	detail := fmt.Sprintf("moved into milestone %s", m.ID)
	switch {
	case m.State == model.MilestonePlanned && task.State == model.TaskQueued:
		err = tx.SetTaskState(ctx, task.ID, model.TaskBacklog, detail)
	case m.State == model.MilestonePlanned && task.State != model.TaskBacklog:
		err = refusef("task %s is %s; a planned milestone takes only work not started", task.ID, task.State)
	case m.State != model.MilestonePlanned && task.State == model.TaskBacklog:
		err = tx.SetTaskState(ctx, task.ID, model.TaskQueued, detail)
	}
	if err != nil {
		return owner.Pending{}, err
	}
	if err := tx.SetTaskMilestone(ctx, task.ID, m.ID); err != nil {
		return owner.Pending{}, err
	}
	if m.State != model.MilestoneAccepting {
		return owner.Pending{}, nil
	}
	return reopenTx(ctx, tx, m, fmt.Sprintf("task %s joined during the acceptance", task.ID))
}

// joinable reads milestone id of project; one that is accepted or closed takes no more tasks.
func joinable(ctx context.Context, tx *store.Tx, project string, id model.MilestoneID) (model.Milestone, error) {
	m, err := tx.Milestone(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return model.Milestone{}, refusef("milestone %q does not exist; list them with 'fanin milestone list'", id)
	}
	if err != nil {
		return model.Milestone{}, err
	}
	if m.Project != project {
		return model.Milestone{}, refusef("milestone %s belongs to project %s, not %s", id, m.Project, project)
	}
	if m.State == model.MilestoneAccepted || m.State == model.MilestoneClosed {
		return model.Milestone{}, refusef("milestone %s is %s; add the task to the next milestone", id, m.State)
	}
	return m, nil
}

// reopenTx moves an accepting milestone back to active and cancels its open acceptance and accept tasks, so the
// acceptance runs again once the new work is merged (SCENARIOS MS-11).
func reopenTx(ctx context.Context, tx *store.Tx, m model.Milestone, why string) (owner.Pending, error) {
	tasks, err := tx.MilestoneTasks(ctx, m.ID)
	if err != nil {
		return owner.Pending{}, err
	}
	var pending owner.Pending
	for _, t := range tasks {
		role := model.MilestoneRole(t)
		if t.State.Terminal() || (role != model.LabelMilestoneAcceptance && role != model.LabelMilestoneAccept) {
			continue
		}
		p, err := owner.CancelTx(ctx, tx, t.ID, "milestone "+string(m.ID)+" reopened: "+why)
		if err != nil {
			return owner.Pending{}, err
		}
		pending.Add(p)
	}
	return pending, tx.SetMilestoneState(ctx, m.ID, model.MilestoneActive, why)
}

// newest returns the newest task of tasks with milestone role, and whether there is one.
func newest(tasks []model.Task, role string) (model.Task, int, bool) {
	for i, t := range slices.Backward(tasks) {
		if model.MilestoneRole(t) == role {
			return t, i, true
		}
	}
	return model.Task{}, -1, false
}
