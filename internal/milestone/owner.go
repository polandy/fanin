package milestone

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/lesson"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// The details of the owner's milestone answers.
const (
	startedDetail  = "started by the owner"
	heldDetail     = "milestone %s held by the owner; it stays planned"
	approvedDetail = "acceptance and release approved by the owner"
	changesDetail  = "the owner requested changes: %s"
	closedDetail   = "closed by the owner: %s"
	// DefaultCloseReason is the reason of a close that gives none.
	DefaultCloseReason = "closed by the owner"
)

// Propose asks the owner to start planned milestone id: its goal and task list (SCENARIOS MS-3). Another open
// milestone or start question of the project, or a milestone without tasks, is ErrRefused.
func (s *Service) Propose(ctx context.Context, id model.MilestoneID) (model.TaskID, error) {
	var (
		task    model.TaskID
		pending owner.Pending
	)
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		m, err := tx.Milestone(ctx, id)
		if err != nil {
			return err
		}
		if _, err := enabled(s.cfg.Current(), m.Project); err != nil {
			return err
		}
		task, pending, err = s.proposeTx(ctx, tx, m)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("milestone: propose %q: %w", id, err)
	}
	s.own.Notify(ctx, pending)
	return task, nil
}

// proposeTx creates the start decision task of planned milestone m and asks its question.
func (s *Service) proposeTx(ctx context.Context, tx *store.Tx, m model.Milestone) (model.TaskID, owner.Pending,
	error) {
	if m.State != model.MilestonePlanned {
		return "", owner.Pending{}, refusef("milestone %s is %s; only a planned milestone is proposed", m.ID, m.State)
	}
	if open, ok, err := tx.OpenMilestone(ctx, m.Project); err != nil {
		return "", owner.Pending{}, err
	} else if ok {
		return "", owner.Pending{}, refusef("project %s already has milestone %s %s; at most one is open (MS-2)",
			m.Project, open.ID, open.State)
	}
	all, err := tx.ProjectTasks(ctx, m.Project)
	if err != nil {
		return "", owner.Pending{}, err
	}
	var members []model.Task
	for _, t := range all {
		if model.MilestoneRole(t) == model.LabelMilestoneStart && !t.State.Terminal() {
			return "", owner.Pending{}, refusef("task %s already asks to start milestone %s; answer it first", t.ID,
				t.Milestone)
		}
		if t.Milestone == m.ID && model.MilestoneRole(t) == "" && !t.State.Terminal() {
			members = append(members, t)
		}
	}
	if len(members) == 0 {
		return "", owner.Pending{}, refusef("milestone %s has no open task; add some with 'fanin task milestone'", m.ID)
	}
	rate := s.throughput(all)
	id, err := tx.NextTaskID(ctx, m.Project)
	if err != nil {
		return "", owner.Pending{}, err
	}
	text := startQuestion(m, members, model.Progress(members).Forecast(rate))
	if err := tx.CreateTask(ctx, model.Task{ID: id, Project: m.Project, Title: "Start milestone " + string(m.ID) +
		": " + m.Title, Prompt: text, Shape: model.ShapeDecision, State: model.TaskNeedsOwner,
		Priority: model.PriorityHigh, Labels: []string{model.LabelMilestoneStart}, Milestone: m.ID}); err != nil {
		return "", owner.Pending{}, err
	}
	pending, err := owner.AskTx(ctx, tx, model.OwnerQuestion{ID: rand.Text(), TaskID: id, Project: m.Project,
		Kind: model.QuestionMilestone, Cause: model.StopApproval, Question: text, Options: []model.Option{
			{Label: AnswerStart, Description: fmt.Sprintf("activate the milestone and queue its %d tasks", len(members))},
			{Label: AnswerHold, Description: "keep it planned; propose it again later"},
		}})
	return id, pending, err
}

// AnswerMilestone runs the owner's answer d to milestone question q in one transaction (SCENARIOS MS-3, MS-7).
func (s *Service) AnswerMilestone(ctx context.Context, q model.OwnerQuestion, d owner.Delivery) (string, error) {
	var pending owner.Pending
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, q.TaskID)
		if err != nil {
			return err
		}
		m, err := tx.Milestone(ctx, task.Milestone)
		if err != nil {
			return err
		}
		if err := tx.AnswerQuestion(ctx, q.ID, d.Recorded(), model.AnsweredByOwner); err != nil {
			return err
		}
		switch role := model.MilestoneRole(task); {
		case role == model.LabelMilestoneStart && d.Text == AnswerStart:
			return startTx(ctx, tx, task, m)
		case role == model.LabelMilestoneStart && d.Text == AnswerHold:
			pending, err = owner.CancelTx(ctx, tx, task.ID, fmt.Sprintf(heldDetail, m.ID))
			return err
		case role == model.LabelMilestoneAccept && d.Text == AnswerApprove:
			return approveTx(ctx, tx, task, m)
		case role == model.LabelMilestoneAccept && d.Text == AnswerChanges && strings.TrimSpace(d.Typed) != "":
			return changesTx(ctx, tx, task, m, d.Typed)
		}
		return fmt.Errorf("%w: %q to question %q of task %s; pick one of its options, %q with --text",
			owner.ErrInvalidAnswer, d.Recorded(), q.ID, task.ID, AnswerChanges)
	})
	if err != nil {
		return "", fmt.Errorf("milestone: answer question %q of task %q: %w", q.ID, q.TaskID, err)
	}
	s.own.Notify(ctx, pending)
	return "", nil
}

// startTx activates milestone m and queues its backlog tasks; a second open milestone is store.ErrMilestoneOpen.
func startTx(ctx context.Context, tx *store.Tx, task model.Task, m model.Milestone) error {
	if err := tx.SetMilestoneState(ctx, m.ID, model.MilestoneActive, startedDetail); err != nil {
		return err
	}
	if err := tx.SetTaskState(ctx, task.ID, model.TaskDone, "milestone "+string(m.ID)+" "+startedDetail); err != nil {
		return err
	}
	tasks, err := tx.MilestoneTasks(ctx, m.ID)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.State == model.TaskBacklog && model.MilestoneRole(t) == "" {
			if err := tx.SetTaskState(ctx, t.ID, model.TaskQueued, "milestone "+string(m.ID)+" started"); err != nil {
				return err
			}
		}
	}
	return nil
}

func approveTx(ctx context.Context, tx *store.Tx, task model.Task, m model.Milestone) error {
	if m.State != model.MilestoneAccepting {
		return refusef("milestone %s is %s, not accepting; its acceptance question is stale", m.ID, m.State)
	}
	if err := tx.SetTaskState(ctx, task.ID, model.TaskDone, approvedDetail); err != nil {
		return err
	}
	return tx.SetMilestoneState(ctx, m.ID, model.MilestoneAccepted, approvedDetail)
}

// changesTx queues the owner's requested change as a task of m and moves m back to active (SCENARIOS MS-7).
func changesTx(ctx context.Context, tx *store.Tx, task model.Task, m model.Milestone, text string) error {
	if m.State != model.MilestoneAccepting {
		return refusef("milestone %s is %s, not accepting; its acceptance question is stale", m.ID, m.State)
	}
	detail := fmt.Sprintf(changesDetail, text)
	if err := tx.SetTaskState(ctx, task.ID, model.TaskDone, detail); err != nil {
		return err
	}
	if err := queueFixTx(ctx, tx, m, text, "the owner's review of the acceptance"); err != nil {
		return err
	}
	if err := tx.SetMilestoneReport(ctx, m.ID, m.Report, m.Rounds+1); err != nil {
		return err
	}
	return tx.SetMilestoneState(ctx, m.ID, model.MilestoneActive, detail)
}

// queueFixTx queues one fix task of milestone m for text, found by source.
func queueFixTx(ctx context.Context, tx *store.Tx, m model.Milestone, text, source string) error {
	id, err := tx.NextTaskID(ctx, m.Project)
	if err != nil {
		return err
	}
	return tx.CreateTask(ctx, model.Task{ID: id, Project: m.Project, Title: title(text), Prompt: fixPrompt(m, text,
		source), Shape: model.ShapePR, OwnerTask: true, Priority: model.PriorityHigh, Milestone: m.ID,
		Size: model.SizeS})
}

// Close closes milestone id for good with reason: its open start, acceptance and accept tasks are canceled, the
// retrospective is written and the next planned milestone is proposed (SCENARIOS MS-13).
func (s *Service) Close(ctx context.Context, id model.MilestoneID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = DefaultCloseReason
	}
	m, err := s.st.Milestone(ctx, id)
	if err != nil {
		return fmt.Errorf("milestone: close %q: %w", id, err)
	}
	if m.State == model.MilestoneClosed {
		return fmt.Errorf("milestone: close %q: %w", id, refusef("milestone %s is already closed", id))
	}
	return s.close(ctx, m, fmt.Sprintf(closedDetail, reason), true)
}

// close closes m with detail and its retrospective; cancelRoles cancels its open role tasks but the release.
func (s *Service) close(ctx context.Context, m model.Milestone, detail string, cancelRoles bool) error {
	retro, err := s.Retro(ctx, m)
	if err != nil {
		return err
	}
	project, hits, err := s.retroLessons(ctx, m)
	if err != nil {
		return err
	}
	var pending owner.Pending
	err = s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		pending = owner.Pending{}
		cur, err := tx.Milestone(ctx, m.ID)
		if err != nil {
			return err
		}
		if cur.State != m.State {
			return fmt.Errorf("%w: milestone %s moved from %s to %s during the close; close it again", ErrRefused, m.ID,
				m.State, cur.State)
		}
		if cancelRoles {
			if pending, err = cancelRolesTx(ctx, tx, m); err != nil {
				return err
			}
		}
		if err := tx.SetMilestoneRetro(ctx, m.ID, retro); err != nil {
			return err
		}
		if project != nil {
			if err := lesson.Record(ctx, tx, m.Project, *project.Quality, project.Lessons.Window.Std(), hits); err != nil {
				return err
			}
		}
		if err := tx.SetMilestoneState(ctx, m.ID, model.MilestoneClosed, detail+"; "+retro); err != nil {
			return err
		}
		next, ok, err := nextPlanned(ctx, tx, m.Project)
		if err != nil || !ok {
			return err
		}
		_, p, err := s.proposeTx(ctx, tx, next)
		if errors.Is(err, ErrRefused) {
			return nil
		}
		pending.Add(p)
		return err
	})
	if err != nil {
		return fmt.Errorf("milestone: close %q: %w", m.ID, err)
	}
	s.own.Notify(ctx, pending)
	return nil
}

func cancelRolesTx(ctx context.Context, tx *store.Tx, m model.Milestone) (owner.Pending, error) {
	tasks, err := tx.MilestoneTasks(ctx, m.ID)
	if err != nil {
		return owner.Pending{}, err
	}
	var pending owner.Pending
	for _, t := range tasks {
		role := model.MilestoneRole(t)
		if role == "" || role == model.LabelMilestoneRelease || t.State.Terminal() || t.State == model.TaskPostMerge {
			continue
		}
		p, err := owner.CancelTx(ctx, tx, t.ID, "milestone "+string(m.ID)+" closed")
		if err != nil {
			return owner.Pending{}, err
		}
		pending.Add(p)
	}
	return pending, nil
}

// nextPlanned returns the oldest planned milestone of project with an open task.
func nextPlanned(ctx context.Context, tx *store.Tx, project string) (model.Milestone, bool, error) {
	ms, err := tx.Milestones(ctx, project)
	if err != nil {
		return model.Milestone{}, false, err
	}
	for _, m := range ms {
		if m.State != model.MilestonePlanned {
			continue
		}
		tasks, err := tx.MilestoneTasks(ctx, m.ID)
		if err != nil {
			return model.Milestone{}, false, err
		}
		if model.Progress(tasks).Total > model.Progress(tasks).Done {
			return m, true, nil
		}
	}
	return model.Milestone{}, false, nil
}
