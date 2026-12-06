package sched

import (
	"context"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// PRChanges lists the paths PR pr of p changes; a PRViews that also implements it feeds the overlap ranking
// (SCENARIOS CH-25).
type PRChanges interface {
	PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error)
}

// changedKey names one head of one PR.
type changedKey struct {
	project string
	pr      int
	head    string
}

// changedFiles returns the paths PR pr of p changes, read again only when its head moved.
func (s *Scheduler) changedFiles(ctx context.Context, p config.Project, pr int) ([]string, error) {
	view, err := s.d.PRs.PRView(ctx, p, pr)
	if err != nil {
		return nil, err
	}
	key := changedKey{project: p.Name, pr: pr, head: view.HeadSHA}
	if files, ok := s.changed[key]; ok {
		return files, nil
	}
	files, err := s.d.PRs.(PRChanges).PRFiles(ctx, p, pr)
	if err != nil {
		return nil, err
	}
	for k := range s.changed {
		if k.project == key.project && k.pr == key.pr {
			delete(s.changed, k)
		}
	}
	s.changed[key] = files
	return files, nil
}

// overlapping returns the ready tasks whose allowed paths match a file an active PR of the project changes; a fix
// lane task, a task continuing a PR and a task without allowed paths never overlap, and an unreadable answer
// defers none (SCENARIOS CH-25).
func (s *Scheduler) overlapping(ctx context.Context, p config.Project, ready []model.Task, open []model.OpenPR,
	fixes map[model.TaskID]bool) map[model.TaskID]bool {
	if _, ok := s.d.PRs.(PRChanges); !ok || s.d.PRs == nil {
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
		files, err := s.changedFiles(ctx, p, o.PR)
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

func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}
