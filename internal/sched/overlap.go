package sched

import (
	"context"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// PRChanges lists the paths PR pr of p changes (SCENARIOS CH-25).
type PRChanges interface {
	PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error)
}

// overlapping returns the ready tasks whose allowed paths match a file an active PR of the project changes; a fix
// lane task, a task continuing a PR and a task without allowed paths never overlap, and an unreadable answer
// defers none (SCENARIOS CH-25).
func (s *Scheduler) overlapping(ctx context.Context, p config.Project, ready []model.Task, open []model.OpenPR,
	fixes map[model.TaskID]bool) map[model.TaskID]bool {
	if s.d.Changes == nil {
		return nil
	}
	var cands []model.Task
	for _, t := range ready {
		if len(t.AllowedPaths) > 0 && t.PR == 0 && !fixes[t.ID] {
			cands = append(cands, t)
		}
	}
	if len(cands) == 0 {
		return nil
	}
	log := s.logFor(p.Name, "", "")
	out := map[model.TaskID]bool{}
	for _, o := range open {
		if o.Class != model.ClassActive || o.PR == 0 {
			continue
		}
		files, err := s.d.Changes.PRFiles(ctx, p, o.PR)
		if err != nil {
			log.WarnContext(ctx, "sched: changed files of an active PR unreadable, ranking without them", "pr", o.PR,
				"err", err)
			continue
		}
		for _, t := range cands {
			if t.ID != o.Task && slices.ContainsFunc(files, func(f string) bool {
				return slices.ContainsFunc(t.AllowedPaths, func(a string) bool { return scope.Match(a, f) })
			}) {
				out[t.ID] = true
			}
		}
	}
	return out
}
