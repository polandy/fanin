package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// CIFixes judges the pull requests of a project against a red base branch (SCENARIOS MG-8).
type CIFixes interface {
	// RedJobs names the workflow file of each failing check of red; the jobs hold also when err names files that could
	// not be read.
	RedJobs(ctx context.Context, p config.Project, red []forge.Check) ([]RedJob, error)
	// FixesRed reports whether open PR pr has only successful, skipped or pending checks and its diff touches every
	// failing job of red.
	FixesRed(ctx context.Context, p config.Project, pr int, red []RedJob) (bool, error)
	// Broken reports whether PR pr has a failed check or is closed unmerged.
	Broken(ctx context.Context, p config.Project, pr int) (bool, error)
	// Merged reports whether PR pr is merged, by fanind or by anyone else.
	Merged(ctx context.Context, p config.Project, pr int) (bool, error)
}

// CIWorkflowUnreadLog is logged when the workflow file of a failing check is unreadable; no workflow change
// counts then.
const CIWorkflowUnreadLog = "sched: workflow file of a failing check unreadable; a workflow change is no fix of it"

// RedJob is a failing check of a red base head and the repo path of its workflow file, "" when unknown.
type RedJob struct {
	Check    string
	Workflow string
}

// openCIHold opens the ci hold of a red base head: none when a lifted hold already stood for that head, else on an
// existing fix task or a new one; lookErr is a fix PR that cannot be read, which opens no hold (SCENARIOS MG-8).
func (s *GateControl) openCIHold(ctx context.Context, p config.Project, log *slog.Logger, head forge.BranchHead,
	red []string) (lookErr, err error) {
	last, err := s.d.Store.LastCIBase(ctx, p.Name)
	if err != nil {
		return nil, err
	}
	if last == head.SHA {
		log.InfoContext(ctx, CIHoldSkippedLog, "sha", head.SHA)
		return nil, nil
	}
	fix, lookErr := s.adoptableFix(ctx, p, head, red)
	if lookErr != nil {
		return lookErr, nil
	}
	if fix != "" {
		s.logFor(p.Name, fix, "").InfoContext(ctx, CIFixAdoptedLog, "sha", head.SHA)
	}
	var d digest.Digest
	if fix == "" {
		if d, err = s.host.baseFailLog(ctx, p, head.SHA); errors.Is(err, forge.ErrRunPending) {
			return fmt.Errorf("set the ci hold of %s: %w", p.Name, err), nil
		}
	}
	if err == nil {
		_, err = s.host.setCIHold(ctx, p, red, head, fix, d)
	}
	return nil, err
}

// adoptableFix returns an unfinished task of p that already fixes red: a fix task of an earlier hold, else a task
// whose open PR has no failed or cancelled check (pending ones still gate) and touches every failing job on head; ""
// when there is none (SCENARIOS MG-8).
func (s *GateControl) adoptableFix(ctx context.Context, p config.Project, head forge.BranchHead,
	red []string) (model.TaskID, error) {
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
	var jobs []RedJob
	for _, t := range tasks {
		pr, err := s.taskPR(ctx, t)
		if err != nil {
			return "", err
		}
		if pr == 0 {
			continue
		}
		if jobs == nil {
			if jobs, err = s.d.CIFixes.RedJobs(ctx, p, failedChecks(head, red)); err != nil {
				s.logFor(p.Name, "", "").WarnContext(ctx, CIWorkflowUnreadLog, "sha", head.SHA, "err", err)
			}
		}
		ok, err := s.d.CIFixes.FixesRed(ctx, p, pr, jobs)
		if err != nil {
			return "", fmt.Errorf("read PR #%d of %s: %w", pr, t.ID, err)
		}
		if ok {
			return t.ID, nil
		}
	}
	return "", nil
}

// failedChecks are the failed checks of head named in red, one per workflow and name.
func failedChecks(head forge.BranchHead, red []string) []forge.Check {
	return slices.DeleteFunc(forge.LatestPerCheck(head.Checks), func(c forge.Check) bool {
		return c.State != forge.CheckFailure || !slices.Contains(red, c.Name)
	})
}

// openFixCandidates are the unfinished tasks of project that no active ci hold names as its fix task.
func (s *GateControl) openFixCandidates(ctx context.Context, project string) ([]model.Task, error) {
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
func (s *GateControl) taskPR(ctx context.Context, t model.Task) (int, error) {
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
