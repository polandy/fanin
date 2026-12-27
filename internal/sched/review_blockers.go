package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/store"
)

// The details and options of the moves a blocker ledger causes.
const (
	// NoProgressDetail is the task detail of a task whose review rounds made no progress.
	NoProgressDetail = "review rounds without progress: "
	// CapDetail is the task detail of a task that spent its review rounds.
	CapDetail = "review round cap reached: "
	// BlockerParkedDetail is the task detail of a PR parked on an owner-decision blocker.
	BlockerParkedDetail = "parked on an owner decision: "
	// HeldDetail ends the review_result detail of a review that did not finish and only holds a not ready: it is no
	// round (SCENARIOS OC-85).
	HeldDetail = ": the review did not finish, its not ready stands"
)

// The options of the owner-decision question of a blocker.
var blockerOptions = []model.Option{
	{Label: model.BlockerFix, Description: "the worker fixes the blocker; resume the task"},
	{Label: model.BlockerAccept, Description: "the blocker counts as resolved and the gate goes on; a new head's review gets your answer as a waiver"},
}

// blockerRound is one review round of the blocker ledger of PR pr.
type blockerRound struct {
	pr  int
	out ledger.Outcome
	// desc is the description fingerprint the review saw, to persist.
	desc string
}

// reviewPosted records a posted review, with its ledger round when it carried blockers, then applies the ledger's
// policy: an owner decision parks the PR, a round without progress or the round cap hands the task to the owner
// (SCENARIOS OC-26 to OC-29).
func (s *GateControl) reviewPosted(ctx context.Context, p config.Project, run model.Run, pr int, out ReviewOutcome) error {
	res := reviewResult{verdict: out.Verdict, head: out.Head, pr: pr, note: reviewResultDetail(pr, nil),
		facts: out.Facts, reading: out.Reading}
	if out.Held {
		res.note += HeldDetail
	}
	if out.Blockers != nil {
		// A copy: the reviewer may share the slice with a review still running.
		out.Blockers = slices.Clone(out.Blockers)
		for i := range out.Blockers {
			out.Blockers[i].Head = out.Head
		}
		prev, prog, err := s.d.Store.BlockerLedger(ctx, p.Name, pr)
		if err != nil {
			return fmt.Errorf("sched: read the blocker ledger of %s#%d: %w", p.Name, pr, err)
		}
		o := ledger.Apply(prev, prog, out.Blockers)
		if out.Held {
			o.Progress, o.Escalate = prog, ledger.EscalationNone
		}
		res.round = &blockerRound{pr: pr, out: o, desc: out.Description}
	} else if out.Verdict == model.ReviewNotReady {
		res.desc = out.Description
	}
	if err := s.reviewEnd(ctx, p, run, model.EventReviewPosted, reviewDetail(pr, out.Head, nil), s.d.Clock.Now(), res,
		out.Findings...); err != nil {
		return err
	}
	if res.round == nil {
		s.noteDescription(run.TaskID, res.desc)
		return nil
	}
	o := res.round.out
	s.noteDescription(run.TaskID, res.round.desc)
	var why string
	switch o.Escalate {
	case ledger.EscalationStalled:
		why = NoProgressDetail + openIDs(o.Ledger) +
			fmt.Sprintf(" (%d rounds in a row without progress, round %d)", o.Progress.Stalled, o.Progress.Rounds)
	case ledger.EscalationCap:
		why = CapDetail + openIDs(o.Ledger) + fmt.Sprintf(" (%d of %d rounds)", o.Progress.Rounds, ledger.MaxRounds)
	}
	switch {
	case len(o.Decisions) > 0:
		return s.parkOnDecision(ctx, p, run, pr, o.Decisions)
	case why != "" && s.d.Arbiter != nil:
		return s.host.arbitrate(ctx, p, run, arbiterCall{pr: pr, why: why, escalated: true})
	case why != "":
		return s.host.toOwner(ctx, p, run, model.TaskNeedsOwner, model.StopOther, why)
	}
	if ok, err := s.host.disputed(ctx, run, o.Ledger); err != nil || ok {
		if err != nil {
			return err
		}
		return s.host.arbitrate(ctx, p, run, arbiterCall{pr: pr})
	}
	return nil
}

// parkOnDecision parks the PR and asks the owner one question for the owner-decision blockers, in one transaction;
// the task is paused with its run kept, so its worker slot is free and the project keeps running.
func (s *GateControl) parkOnDecision(ctx context.Context, p config.Project, run model.Run, pr int,
	decisions []model.Blocker) error {
	var lines []string
	for _, b := range decisions {
		lines = append(lines, fmt.Sprintf("%s: %s (evidence: %s; done when: %s)", b.ID, b.Summary, b.Evidence,
			b.Acceptance))
	}
	text := fmt.Sprintf("%s: the review of PR #%d needs your decision:\n%s", p.Name, pr, strings.Join(lines, "\n"))
	return s.host.parkKeeping(ctx, p, run, model.StopBlocker, func(ctx context.Context, tx *store.Tx) (string, error) {
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: run.TaskID, RunID: run.ID, Kind: model.QuestionBlocker,
			Cause: model.StopBlocker, AllowText: true, Question: text, Options: blockerOptions, Recommended: 0})
		return BlockerParkedDetail + openIDs(decisions), err
	})
}

// openIDs lists the IDs of the open blockers of l.
func openIDs(l []model.Blocker) string {
	var ids []string
	for _, b := range l {
		if b.Open() {
			ids = append(ids, b.ID)
		}
	}
	return strings.Join(ids, ", ")
}

// DescriptionHint ends the review nudge of a review that blocks only on the PR title or body (OC-30).
const DescriptionHint = "Only the PR title or body blocks: fix it with `gh pr edit`, or call `" + PushToolName +
	"` with your branch and the whole new body (and the title); no new commit is needed; fanin reviews again when it changed."

// descriptionOnly reports whether the open blockers of ledger all rest on the description and there is one.
func descriptionOnly(ledger []model.Blocker) bool {
	only := false
	for _, b := range ledger {
		if !b.Open() {
			continue
		}
		if b.Class != model.BlockerDescription {
			return false
		}
		only = true
	}
	return only
}

// noteDescription remembers the description fingerprint a not-ready review saw; an empty one forgets it.
func (s *GateControl) noteDescription(id model.TaskID, fingerprint string) {
	if fingerprint == "" {
		delete(s.host.descReviews(), id)
		return
	}
	s.host.descReviews()[id] = fingerprint
}

// descriptionChanged reports whether the live PR title or body differs from the one the last not-ready review saw.
func (s *GateControl) descriptionChanged(ctx context.Context, p config.Project, run model.Run, pr int) bool {
	if s.d.PRs == nil {
		return false
	}
	seen, err := s.descriptionSeen(ctx, p, run, pr)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: reviewed description unreadable; not reviewing again",
			"pr", pr, "err", err)
		return false
	}
	if seen == "" {
		return false
	}
	live, err := s.d.PRs.PRView(ctx, p, pr)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: PR description unreadable; not reviewing again",
			"pr", pr, "err", err)
		return false
	}
	return review.Fingerprint(live) != seen
}

// descriptionSeen is the fingerprint of the PR text the last not-ready review saw, "" when none is stored.
func (s *GateControl) descriptionSeen(ctx context.Context, p config.Project, run model.Run, pr int) (string, error) {
	if seen, ok := s.host.descReviews()[run.TaskID]; ok {
		return seen, nil
	}
	stored, err := s.d.Store.DescriptionSeen(ctx, p.Name, pr)
	if err != nil {
		return "", fmt.Errorf("sched: read the reviewed description of %s#%d: %w", p.Name, pr, err)
	}
	if stored != "" {
		s.host.descReviews()[run.TaskID] = stored
	}
	return stored, nil
}

// descriptionSuffix is the nudge tail for a review that blocks only on the PR description, else empty; it reads the
// stored ledger and fingerprint, so a restart keeps it. An unreadable store adds no hint.
func (s *GateControl) descriptionSuffix(ctx context.Context, p config.Project, run model.Run, pr int) string {
	seen, err := s.d.Store.DescriptionSeen(ctx, p.Name, pr)
	if err == nil && seen != "" {
		var ledger []model.Blocker
		if ledger, _, err = s.d.Store.BlockerLedger(ctx, p.Name, pr); err == nil && descriptionOnly(ledger) {
			return " " + DescriptionHint
		}
	}
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: description hint state unreadable; no hint",
			"pr", pr, "err", err)
	}
	return ""
}

// nudgesSpent parks the task on the owner once the review nudges are used up, naming the open blockers.
func (s *GateControl) nudgesSpent(ctx context.Context, p config.Project, run model.Run, pr int, paused string, spent int) error {
	s.d.Stats.NudgeAvoided()
	detail := fmt.Sprintf("%s; review nudges spent: %d of %d", paused, spent, ReviewNudges)
	if b := s.host.openBlockers(ctx, p, run, pr); b != "" {
		detail += "; open blockers: " + b
	}
	return s.host.pauseReview(ctx, p, run, model.StopBudget, detail)
}
