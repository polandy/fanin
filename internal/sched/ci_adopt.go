package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// CIFixes judges the pull requests of a project against a red base branch (SCENARIOS MG-8).
type CIFixes interface {
	// FixesRed reports whether open PR pr is green on every check and its diff touches a failing job of red.
	FixesRed(ctx context.Context, p config.Project, pr int, red []string) (bool, error)
	// Merged reports whether PR pr is merged, by fanind or by anyone else.
	Merged(ctx context.Context, p config.Project, pr int) (bool, error)
}

// openCIHold opens the ci hold of a red base head: none when a lifted hold already stood for that head, else on an
// existing fix task or a new one (SCENARIOS MG-8).
func (s *Scheduler) openCIHold(ctx context.Context, j mergeJob, sha string, red []string) (mergeEnd, bool) {
	last, err := s.d.Store.LastCIBase(ctx, j.p.Name)
	if err != nil {
		return mergeEnd{err: err}, true
	}
	if last == sha {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, CIHoldSkippedLog, "sha", sha)
		return mergeEnd{}, false
	}
	fix, err := s.adoptableFix(ctx, j.p, red)
	if err != nil {
		return mergeEnd{owner: fmt.Sprintf("%s%s: cannot look for an existing fix of the red %s: %v", MergeErrorDetail,
			j.ref(), j.p.Base, err)}, true
	}
	if fix != "" {
		s.logFor(j.p.Name, fix, "").InfoContext(ctx, CIFixAdoptedLog, "sha", sha)
	}
	if _, err := s.setCIHold(ctx, j.p, red, sha, fix); err != nil {
		return mergeEnd{err: err}, true
	}
	return mergeEnd{}, false
}

// adoptableFix returns an unfinished task of p that already fixes red: a fix task of an earlier hold, else a task
// whose open PR is green and touches a failing job; "" when there is none (SCENARIOS MG-8).
func (s *Scheduler) adoptableFix(ctx context.Context, p config.Project, red []string) (model.TaskID, error) {
	tasks, err := s.openFixCandidates(ctx, p.Name)
	if err != nil {
		return "", err
	}
	for _, t := range tasks {
		if strings.HasPrefix(t.Title, CIFixTitle) {
			return t.ID, nil
		}
	}
	if s.d.CIFixes == nil {
		return "", nil
	}
	for _, t := range tasks {
		pr, err := s.taskPR(ctx, t)
		if err != nil {
			return "", err
		}
		if pr == 0 {
			continue
		}
		ok, err := s.d.CIFixes.FixesRed(ctx, p, pr, red)
		if err != nil {
			return "", fmt.Errorf("read PR #%d of %s: %w", pr, t.ID, err)
		}
		if ok {
			return t.ID, nil
		}
	}
	return "", nil
}

// openFixCandidates are the unfinished tasks of project that no active ci hold names as its fix task.
func (s *Scheduler) openFixCandidates(ctx context.Context, project string) ([]model.Task, error) {
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the open tasks: %w", err)
	}
	holds, err := s.d.Store.Holds(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("read the holds of %s: %w", project, err)
	}
	var out []model.Task
	for _, t := range tasks {
		if t.Project != project || t.State == model.TaskPostMerge {
			continue
		}
		if !slices.ContainsFunc(holds, func(h model.Hold) bool { return h.Kind == model.HoldCI && h.FixTask == t.ID }) {
			out = append(out, t)
		}
	}
	return out, nil
}

// taskPR returns the open PR of t: the one it was given, else the one its last run reported; 0 when none.
func (s *Scheduler) taskPR(ctx context.Context, t model.Task) (int, error) {
	if t.PR > 0 {
		return t.PR, nil
	}
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return 0, fmt.Errorf("read the runs of %s: %w", t.ID, err)
	}
	for i := len(runs) - 1; i >= 0; i-- {
		if r := runs[i].Result; r != nil && r.Kind == model.ResultDonePR {
			return r.PR, nil
		}
	}
	return 0, nil
}
