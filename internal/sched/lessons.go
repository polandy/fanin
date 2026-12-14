package sched

import (
	"context"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// redCauses is the checklist of p's red causes over its lessons window (SCENARIOS RC-2, RC-5). The checklist is advice,
// so an unreadable store or template is logged and gives none.
func (s *Scheduler) redCauses(ctx context.Context, p config.Project) []prompt.Lesson {
	if p.Lessons.Max <= 0 {
		return nil
	}
	now := s.d.Clock.Now()
	rows, err := s.d.Store.RedCauses(ctx, p.Name, now.Add(-p.Lessons.Window.Std()), now)
	if err != nil {
		s.logFor(p.Name, "", "").WarnContext(ctx, "sched: red causes unreadable; prompt without lessons", "err", err)
		return nil
	}
	causes := make([]model.RedCause, len(rows))
	for i, r := range rows {
		causes[i] = r.Cause
	}
	ls, err := lessonsOf(model.CountRedCauses(causes), p.Lessons.Max, p.Lessons.Lines, prompt.LessonLine)
	if err != nil {
		s.logFor(p.Name, "", "").WarnContext(ctx, "sched: lessons unrenderable; prompt without lessons", "err", err)
		return nil
	}
	return ls
}

// taskRedCauses is the checklist of a PR task's worker prompt; other shapes open no PR and get none.
func (s *Scheduler) taskRedCauses(ctx context.Context, p config.Project, task model.Task) []prompt.Lesson {
	if task.Shape != model.ShapePR {
		return nil
	}
	return s.redCauses(ctx, p)
}

// lessonsOf is the checklist of the first max lesson causes of ranked (model.CountRedCauses order), each with its
// override line or its shipped one; infra and other are skipped and max 0 is none (SCENARIOS RC-2 to RC-4).
func lessonsOf(ranked []model.RedCauseCount, maxCauses int, overrides map[string]string,
	lineOf func(cause string) (string, error)) ([]prompt.Lesson, error) {
	var out []prompt.Lesson
	for _, rc := range ranked {
		if len(out) >= min(maxCauses, prompt.MaxLessons) {
			break
		}
		if !rc.Cause.Lesson() {
			continue
		}
		line := strings.TrimSpace(overrides[string(rc.Cause)])
		if line == "" {
			var err error
			if line, err = lineOf(string(rc.Cause)); err != nil {
				return nil, err
			}
		}
		out = append(out, prompt.Lesson{Cause: string(rc.Cause), Count: rc.Count, Line: line})
	}
	return out, nil
}
