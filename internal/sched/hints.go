package sched

import (
	"cmp"
	"context"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/store"
)

// failLog reads the failed CI log into a digest for the fix nudge and feeds its failing tests to the suspect-test
// table (GH-21); an unreadable log is warned about and the digest says so.
func (s *Scheduler) failLog(ctx context.Context, p config.Project, run model.Run, pr int) failText {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	raw, err := s.d.FailLog.FailedLog(ctx, p, pr)
	if err != nil {
		log.WarnContext(ctx, "sched: failed step log unreadable; nudging with a digest that says so", "pr", pr, "err", err)
		return failText{Log: digest.Unreadable(err).Render(digest.MaxBytes)}
	}
	d := digest.Parse(raw)
	if err := s.recordFailingTests(ctx, p, run, d.Tests()); err != nil {
		log.WarnContext(ctx, "sched: failing tests not recorded as suspects", "pr", pr, "err", err)
	}
	return failText{Log: d.Render(digest.MaxBytes), Lint: d.Lint(cmp.Or(p.FixLintLines, digest.DefaultLintLines))}
}

// recordFailingTests reports each failing test once per task to the suspect-test table, which queues a fix task
// when unrelated tasks name the same test (BR-2, GH-21).
func (s *Scheduler) recordFailingTests(ctx context.Context, p config.Project, run model.Run, tests []string) error {
	if len(tests) == 0 {
		return nil
	}
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, test := range tests {
			key := model.SuspectKey(test)
			rows, err := tx.SuspectTests(ctx, p.Name, key)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(rows, func(r model.SuspectTest) bool { return r.TaskID == run.TaskID }) {
				continue
			}
			fix, err := queueSuspectFix(ctx, tx, p, run, key)
			if err != nil {
				return err
			}
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: p.Name, Test: key, TaskID: run.TaskID,
				RunID: run.ID, FixTask: fix}); err != nil {
				return err
			}
		}
		return nil
	})
}

// alsoReview is the review comment's text for a RED that names a review besides its cause, else "" (GH-17).
func (s *Scheduler) alsoReview(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) string {
	if !slices.Contains(res.Also, gate.CauseReview) {
		return ""
	}
	return s.reviewHint(ctx, p, run, pr, "")
}

// reviewHint is the review comment's text for the review nudge; an unreadable review is warned about and the gate's
// reasons stand in.
func (s *Scheduler) reviewHint(ctx context.Context, p config.Project, run model.Run, pr int, why string) string {
	if s.d.ReviewText == nil {
		return why
	}
	text, err := s.d.ReviewText.ReviewText(ctx, p, pr)
	if err != nil || text == "" {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: review text unreadable; nudging with the gate reasons",
			"pr", pr, "err", err)
		return why
	}
	return text
}

// openBlockers is the Blockers section of the latest review for the owner's pause detail, "" when unreadable or absent.
func (s *Scheduler) openBlockers(ctx context.Context, p config.Project, run model.Run, pr int) string {
	if s.d.ReviewText == nil {
		return ""
	}
	text, err := s.d.ReviewText.ReviewText(ctx, p, pr)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: review text unreadable; pausing without the blockers",
			"pr", pr, "err", err)
		return ""
	}
	return review.OpenBlockers(text)
}
