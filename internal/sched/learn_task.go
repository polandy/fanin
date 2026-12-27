package sched

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The options of the learn question; the answer only acknowledges it (SCENARIOS LR-6).
const (
	LearnAddPaths  = "Add learn.allowed_paths"
	LearnTurnOff   = "Turn learning off"
	learnPromoted  = "learn.allowed_paths is set; the learn task is queued"
	learnQueuedLog = "learn task queued"
)

// learnOnRed evaluates the learn trigger of p and cause after a red verdict; learning is advisory, so an unreadable
// store is logged and queues nothing (SCENARIOS LR-1, LR-2).
func (s *Scheduler) learnOnRed(ctx context.Context, p config.Project, cause model.RedCause) {
	if !cause.Lesson() || !p.Learn.On() {
		return
	}
	if err := s.learn(ctx, p, cause); err != nil {
		s.logFor(p.Name, "", "").WarnContext(ctx, "sched: learn trigger failed; no learn task queued", "cause", cause,
			"err", err)
	}
}

// ownerEvent applies an owner_go or owner_intervened event.
func (s *Scheduler) ownerEvent(ctx context.Context, p config.Project, ev model.Event) error {
	if ev.Type == model.EventOwnerGo {
		return s.ownerGo(ctx, p, ev.TaskID, ev.Attrs[model.AttrHead])
	}
	s.learnOnIntervened(ctx, p, ev.Attrs[model.AttrKind])
	return nil
}

// learnOnIntervened evaluates the learn trigger of p and the owner workaround kind after an owner_intervened event;
// learning is advisory, so an unreadable store is logged and queues nothing (SCENARIOS LR-10).
func (s *Scheduler) learnOnIntervened(ctx context.Context, p config.Project, kind string) {
	cause := model.RedCause(kind)
	if !cause.Intervention() || !p.Learn.On() {
		return
	}
	if err := s.learn(ctx, p, cause); err != nil {
		s.logFor(p.Name, "", "").WarnContext(ctx, "sched: learn trigger failed; no learn task queued", "cause", cause,
			"err", err)
	}
}

// learn queues one learn task for the cause of p that the most tasks hit, once they reach learn.threshold since the
// later of the window start and the last learn merge and no limit forbids it; cause is the one that just recurred
// (SCENARIOS LR-1, LR-2, LR-5, LR-6, LR-25, LR-31).
func (s *Scheduler) learn(ctx context.Context, p config.Project, cause model.RedCause) error {
	now, window := s.d.Clock.Now(), p.Lessons.Window.Std()
	rows, err := s.d.Store.LearnOf(ctx, p.Name, cause)
	if err != nil {
		return err
	}
	if state, _ := learn.Decide(rows, now, window); state == learn.Open {
		if err := s.promoteLearn(ctx, p, rows); err != nil {
			return err
		}
	}
	v, err := s.learnCandidate(ctx, p, now)
	if err != nil || v.Cause == "" {
		return err
	}
	cause, count := v.Cause, v.Count
	id, dropped, skip, err := s.createLearnTask(ctx, p, v)
	if err != nil {
		return err
	}
	s.learnSkipped(ctx, p, string(cause), skip)
	if id == "" {
		return nil
	}
	s.logFor(p.Name, id, "").InfoContext(ctx, learnQueuedLog, "cause", cause, "count", count, "dropped", dropped)
	if len(p.Learn.AllowedPaths) > 0 {
		return nil
	}
	return s.askLearn(ctx, p, id, cause, count)
}

// createLearnTask creates the learn task of v unless its cause got one meanwhile or a limit forbids it; id is then "".
func (s *Scheduler) createLearnTask(ctx context.Context, p config.Project, v learn.Vars) (id model.TaskID,
	dropped int, skip learnSkip, err error) {
	cause, window := v.Cause, v.Window
	text, dropped := learn.Text(v)
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		id, skip = "", learnSkip{}
		rows, err := tx.LearnOf(ctx, p.Name, cause)
		if err != nil {
			return err
		}
		if st, _ := learn.Decide(rows, tx.Now(), window); st != learn.Count {
			return nil
		}
		if skip, err = learnLimit(ctx, tx, p, ""); err != nil || skip.reason != "" {
			return err
		}
		if id, err = tx.NextTaskID(ctx, p.Name); err != nil {
			return err
		}
		task := model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: learn.Title(cause), Prompt: text,
			OwnerTask: true, Priority: model.PriorityHigh, Labels: []string{model.LabelLearn},
			AllowedPaths: p.Learn.AllowedPaths}
		if len(p.Learn.AllowedPaths) == 0 {
			task.State = model.TaskBacklog
		}
		if err := tx.CreateTask(ctx, task); err != nil {
			return err
		}
		return tx.CreateLearn(ctx, model.LearnTask{TaskID: id, Project: p.Name, Cause: cause, Count: v.Hits,
			Threshold: p.Learn.Threshold, Window: window, Dropped: dropped})
	})
	return id, dropped, skip, err
}

// askLearn tells the owner that the learn task id waits in the backlog until learn.allowed_paths is set (LR-6).
func (s *Scheduler) askLearn(ctx context.Context, p config.Project, id model.TaskID, cause model.RedCause,
	count int) error {
	if s.d.Owner == nil {
		return nil
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: id, Project: p.Name, Kind: model.QuestionLearn,
		Cause: model.StopOther,
		Question: fmt.Sprintf("%s: the cause %s hit %d tasks within %s, so learn task %s was created, but "+
			"learn.enabled is true without learn.allowed_paths in projects/%s.yaml, so it waits in the backlog. "+
			"Add learn.allowed_paths (e.g. CLAUDE.md, .claude/skills/<skill>/, scripts/lint/); the next %s red queues it.",
			p.Name, cause, count, learn.Span(p.Lessons.Window.Std()), id, p.Name, cause),
		Options: []model.Option{
			{Label: LearnAddPaths, Description: "set learn.allowed_paths in the project file and reload"},
			{Label: LearnTurnOff, Description: "set learn.enabled: false and cancel the learn task"}},
		Recommended: 0}
	if _, err := s.d.Owner.AskNote(ctx, q); err != nil {
		return fmt.Errorf("sched: ask the owner about learn task %s: %w", id, err)
	}
	return nil
}

// promoteLearn queues a backlog learn task of rows with learn.allowed_paths once they are set and closes its question.
func (s *Scheduler) promoteLearn(ctx context.Context, p config.Project, rows []model.LearnRow) error {
	if len(p.Learn.AllowedPaths) == 0 {
		return nil
	}
	i := slices.IndexFunc(rows, func(r model.LearnRow) bool { return r.State == model.TaskBacklog })
	if i < 0 {
		return nil
	}
	id := rows[i].TaskID
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskAllowedPaths(ctx, id, p.Learn.AllowedPaths); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, id, model.TaskQueued, learnPromoted); err != nil {
			return err
		}
		return tx.CloseTaskQuestions(ctx, id, model.QuestionLearn, learnPromoted)
	})
	if err != nil {
		return fmt.Errorf("sched: queue the backlog learn task %s: %w", id, err)
	}
	s.logFor(p.Name, id, "").InfoContext(ctx, learnQueuedLog, "cause", rows[i].Cause, "from", model.TaskBacklog)
	return nil
}
