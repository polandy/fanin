package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const dayLayout = "2006-01-02"

// learnRoute queues the diagnosis task of the largest recurring owner cost when operator.fix_project is set; the
// route is advisory, so an unreadable count or config is logged and queues nothing (SCENARIOS LR-25, LR-26).
func (s *Scheduler) learnRoute(ctx context.Context) {
	fix := s.d.Config.Operator.FixProject
	if fix == "" {
		return
	}
	if err := s.routeDiagnosis(ctx, fix); err != nil {
		s.logFor(fix, "", "").WarnContext(ctx, "sched: diagnosis route failed; no diagnosis task queued", "err", err)
	}
}

// answered re-asks what an answer left open and, for an answer with an option, runs the route (SCENARIOS LR-25).
func (s *Scheduler) answered(ctx context.Context, ev model.Event) {
	s.reask(ctx, ev.TaskID)
	if ev.Attrs[model.AttrAnswer] != "" {
		s.learnRoute(ctx)
	}
}

// routeDiagnosis picks the eligible key with the most tasks and queues its diagnosis task in project fix.
func (s *Scheduler) routeDiagnosis(ctx context.Context, fix string) error {
	p, ok := s.d.Config.Project(fix)
	if !ok {
		return fmt.Errorf("%w: operator.fix_project %q; name a project of the config", config.ErrUnknownProject, fix)
	}
	now, window := s.d.Clock.Now(), p.Lessons.Window.Std()
	if window <= 0 {
		return nil
	}
	from := now.Add(-window)
	stats, err := s.d.Store.StatsCauses(ctx, "", from, now)
	if err != nil {
		return err
	}
	rows, err := s.d.Store.DiagnosisRows(ctx)
	if err != nil {
		return err
	}
	counts := slices.DeleteFunc(slices.Clone(stats.Counts), func(c model.CauseCount) bool {
		return c.Tasks < learn.RouteThreshold || !learn.RouteSignal(c.Key)
	})
	slices.SortFunc(counts, func(a, b model.CauseCount) int {
		if a.Tasks != b.Tasks {
			return b.Tasks - a.Tasks
		}
		return strings.Compare(a.Key, b.Key)
	})
	for _, c := range counts {
		if reason := learn.RouteOwn(rows, c.Key, now, window); reason != "" {
			s.routeSkipped(ctx, fix, c.Key, reason, now)
			continue
		}
		if reason := learn.RouteLimit(rows, now); reason != "" {
			s.routeSkipped(ctx, fix, c.Key, reason, now)
			return nil
		}
		return s.createDiagnosis(ctx, p, c, from, now)
	}
	return nil
}

// routeSkipped logs why a key queued no diagnosis, once per key, reason and day.
func (s *Scheduler) routeSkipped(ctx context.Context, fix, key, reason string, now time.Time) {
	mark, day := key+" "+reason, now.Format(dayLayout)
	if s.routeLogged[mark] == day {
		return
	}
	if s.routeLogged == nil {
		s.routeLogged = map[string]string{}
	}
	s.routeLogged[mark] = day
	s.logFor(fix, "", "").InfoContext(ctx, "sched: diagnosis route skipped", "key", key, "reason", reason)
}

// createDiagnosis creates the diagnosis task of c and its learn row in one transaction.
func (s *Scheduler) createDiagnosis(ctx context.Context, p config.Project, c model.CauseCount,
	from, now time.Time) error {
	window := p.Lessons.Window.Std()
	projects, err := s.d.Store.CauseProjects(ctx, c.Key, from, now)
	if err != nil {
		return err
	}
	events, err := s.d.Store.CauseEvents(ctx, c.Key, from, now, learn.MaxDiagnoseEvents)
	if err != nil {
		return err
	}
	text, dropped := learn.DiagnoseText(learn.DiagnoseVars{Key: c.Key, Count: c.Tasks, Threshold: learn.RouteThreshold,
		Window: window, Projects: projects, Events: events})
	var id model.TaskID
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		rows, err := tx.DiagnosisRows(ctx)
		if err != nil {
			return err
		}
		if learn.RouteOwn(rows, c.Key, tx.Now(), window) != "" || learn.RouteLimit(rows, tx.Now()) != "" {
			return nil
		}
		if id, err = tx.NextTaskID(ctx, p.Name); err != nil {
			return err
		}
		task := model.Task{ID: id, Project: p.Name, Shape: model.ShapeAnalysis, Title: learn.DiagnoseTitle(c.Key),
			Prompt: text, OwnerTask: true, OwnerModel: learn.DiagnoseModel, Priority: model.PriorityHigh,
			Labels: []string{model.LabelLearn}}
		if err := tx.CreateTask(ctx, task); err != nil {
			return err
		}
		return tx.CreateLearn(ctx, model.LearnTask{TaskID: id, Project: p.Name, Cause: model.RedCause(c.Key),
			Count: c.Tasks, Threshold: learn.RouteThreshold, Window: window, Dropped: dropped, Kind: model.LearnDiagnosis})
	})
	if err != nil || id == "" {
		return err
	}
	s.logFor(p.Name, id, "").InfoContext(ctx, "diagnosis task queued", "key", c.Key, "count", c.Tasks, "dropped", dropped)
	return nil
}
