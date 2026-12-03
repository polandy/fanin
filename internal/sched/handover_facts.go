package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// saveWork commits and pushes the uncommitted work of the spent run, stopped before, and notes it as open
// (SCENARIOS AW-36); a failed save is noted and logged and never holds the handover.
func (s *Scheduler) saveWork(ctx context.Context, p config.Project, run model.Run, tree string, ho *prompt.Handover) {
	if s.d.Branches == nil {
		ho.Open = append(ho.Open, fmt.Sprintf(openUnsaved, ErrNoBranchWork))
		return
	}
	hash, err := s.d.Branches.Save(ctx, p, tree, ho.Branch, fmt.Sprintf(wipMessage, run.Number))
	switch {
	case err != nil:
		s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: cannot save the spent run's work",
			"worktree", tree, "branch", ho.Branch, "err", err)
		ho.Open = append(ho.Open, fmt.Sprintf(openUnsaved, err))
	case hash != "":
		ho.Open = append(ho.Open, savedNote(hash, ho.Branch))
	}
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

// launchHandedOver starts the fresh run with the full handover, unless the task moved on while the facts were read.
func (s *Scheduler) launchHandedOver(ctx context.Context, p config.Project, task model.Task, next model.Run,
	ho prompt.Handover) {
	log := s.logFor(p.Name, task.ID, next.ID)
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil {
		s.spawnFailed(ctx, p, next, fmt.Errorf("sched: read the runs of %s: %w", task.ID, err))
		return
	}
	if last := runs[len(runs)-1]; last.ID != next.ID || last.State != model.RunStarting {
		log.InfoContext(ctx, "sched: handover dropped; the task moved on", "run", last.ID, "state", last.State)
		return
	}
	spec, _, err := s.spec(p, task, next.Hint, "", ho.Markdown())
	if err != nil {
		s.spawnFailed(ctx, p, next, err)
		return
	}
	s.launch(ctx, p, task, next, spec)
}

// verifyStep folds one verify progress note into the running step and the last failed one: a pass clears the
// failure, a fail or timeout names the step it ended (SCENARIOS AW-35).
func verifyStep(note, step, failed string) (string, string) {
	switch faninmcp.Outcome(note) {
	case faninmcp.OutcomePass:
		return "", ""
	case faninmcp.OutcomeFail, faninmcp.OutcomeTimeout:
		return "", fmt.Sprintf(failedStep, step, note)
	case faninmcp.OutcomeBusy:
		return "", failed
	}
	return note, failed
}
