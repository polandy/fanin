package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// saveWork commits and pushes the uncommitted work of the spent run, stopped before, and notes it as open
// (SCENARIOS AW-36); a failed save is noted and logged and never holds the handover.
func (s *Scheduler) saveWork(ctx context.Context, p config.Project, run model.Run, tree string, ho *prompt.Handover) {
	hash, err := s.saveBranch(ctx, p, run, tree, ho.Branch)
	switch {
	case err != nil:
		ho.Open = append(ho.Open, fmt.Sprintf(openUnsaved, err))
	case hash != "":
		ho.Open = append(ho.Open, savedNote(hash, ho.Branch))
	}
}

// saveBranch commits the uncommitted work of the stopped run in tree and pushes its commits to branch; it returns
// the new commit, and a failed save is logged.
func (s *Scheduler) saveBranch(ctx context.Context, p config.Project, run model.Run, tree, branch string) (string,
	error) {
	if s.d.Branches == nil {
		return "", ErrNoBranchWork
	}
	hash, err := s.d.Branches.Save(ctx, p, tree, branch, fmt.Sprintf(wipMessage, run.Number))
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: cannot save the spent run's work",
			"worktree", tree, "branch", branch, "err", err)
	}
	return hash, err
}

// branchFacts reads the branch's commits, the PR with its checks and a red review's text into ho (SCENARIOS
// AW-35); an unreadable fact is named in its section, never guessed.
func (s *Scheduler) branchFacts(ctx context.Context, p config.Project, hasTree bool, pr int, ho *prompt.Handover) {
	if hasTree {
		var l BranchLog
		err := ErrNoBranchWork
		if s.d.Branches != nil {
			l, err = s.d.Branches.Log(ctx, p, ho.Worktree)
		}
		if err != nil {
			ho.Commits = []string{fmt.Sprintf(unreadFact, err)}
		} else {
			ho.Commits, ho.DiffStat = l.Commits, l.Stat
		}
	}
	if pr == 0 {
		return
	}
	var view forge.PR
	err := ErrNoPRView
	if s.d.PRs != nil {
		view, err = s.d.PRs.PRView(ctx, p, pr)
	}
	if err != nil {
		ho.PR = []string{fmt.Sprintf(unreadFact, err)}
		return
	}
	ho.PR = []string{fmt.Sprintf(prLine, view.Number, view.State, view.HeadSHA[:min(shortSHA, len(view.HeadSHA))])}
	red := false
	for _, c := range view.Checks {
		ho.PR = append(ho.PR, fmt.Sprintf(checkLine, c.Name, c.State))
		red = red || (c.Name == gate.ReviewContext && c.State == forge.CheckFailure)
	}
	if !red || s.d.ReviewText == nil {
		return
	}
	text, err := s.d.ReviewText.ReviewText(ctx, p, pr)
	if err != nil {
		text = fmt.Sprintf(unreadFact, err)
	}
	ho.Review = text
}

// errModeChanged is a handed-over run recorded in auto whose kind runs another mode by its launch (SCENARIOS PM-18).
var errModeChanged = errors.New("sched: the kind's permission mode changed since the handover")

// launchHandedOver starts the fresh run with the full handover, unless the task moved on while the facts were read.
func (s *Scheduler) launchHandedOver(ctx context.Context, p config.Project, task model.Task, next model.Run,
	ho prompt.Handover) {
	log := s.logFor(p.Name, task.ID, next.ID)
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil {
		// An unread store is no failed spawn: the launch reads again.
		s.failWith(ctx, log, fmt.Errorf("sched: read the runs of %s: %w", task.ID, err))
		s.launchLater(ctx, log, p, task, next, ho)
		return
	}
	if last := runs[len(runs)-1]; last.ID != next.ID || last.State != model.RunStarting {
		log.InfoContext(ctx, "sched: handover dropped; the task moved on", "run", last.ID, "state", last.State)
		return
	}
	spec, _, err := s.spec(ctx, p, task, next.Hint, "", ho.Markdown())
	if err != nil {
		s.spawnFailed(ctx, p, next, err)
		return
	}
	if next.PermissionMode == model.PermissionAuto && spec.PermissionMode != model.PermissionAuto {
		s.spawnFailed(ctx, p, next, fmt.Errorf("%w: run %s recorded %s at its handover, its kind now runs %s; a retry "+
			"of the task starts a fresh run in that mode", errModeChanged, next.ID, next.PermissionMode, spec.PermissionMode))
		return
	}
	spec.PermissionMode = next.PermissionMode // the mode its run_started recorded (PM-18)
	s.launch(ctx, p, task, next, spec)
}

// launchLater runs launchHandedOver again after RetryAfter.
func (s *Scheduler) launchLater(ctx context.Context, log *slog.Logger, p config.Project, task model.Task,
	next model.Run, ho prompt.Handover) {
	wake := s.d.Clock.After(RetryAfter)
	s.goCounted(ctx, log, func(ctx context.Context) {
		select {
		case <-wake:
		case <-ctx.Done():
			return
		}
		s.post(ctx, func(ctx context.Context) { s.launchHandedOver(ctx, p, task, next, ho) })
	})
}

// mergeFacts is what the branch's last merge commit dropped or left conflicted; a branch work that cannot inspect
// merges, or an unreadable merge, is a line saying so, never a clean answer.
func (s *Scheduler) mergeFacts(ctx context.Context, p config.Project, tree string) string {
	mi, ok := s.d.Branches.(MergeInspector)
	if !ok {
		return ""
	}
	out, err := mi.MergeFacts(ctx, p, tree)
	if err != nil {
		return fmt.Sprintf(unreadFact, err)
	}
	return out
}

// savedNote is the open note of a spent run's work that fanind committed as hash and pushed to branch.
func savedNote(hash, branch string) string { return fmt.Sprintf(openSaved, hash, branch) }
