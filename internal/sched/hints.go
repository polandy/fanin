package sched

import (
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
func (s *Scheduler) failLog(ctx context.Context, p config.Project, run model.Run, pr int) string {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	raw, err := s.d.FailLog.FailedLog(ctx, p, pr)
	if err != nil {
		log.WarnContext(ctx, "sched: failed step log unreadable; nudging with a digest that says so", "pr", pr, "err", err)
		return digest.Unreadable(err).Render(digest.MaxBytes)
	}
	d := digest.Parse(raw)
	if err := s.recordFailingTests(ctx, p, run, d); err != nil {
		log.WarnContext(ctx, "sched: failing tests not recorded as suspects", "pr", pr, "err", err)
	}
	return d.Render(digest.MaxBytes)
}

// baseFailLog reads the failed run of the red base head sha into a digest; it is empty when the forge cannot read
// a commit's log, and an unreadable log is warned about and the digest says so.
func (s *Scheduler) baseFailLog(ctx context.Context, p config.Project, sha string) digest.Digest {
	fl, ok := s.d.FailLog.(BaseFailLogs)
	if !ok {
		return digest.Digest{}
	}
	raw, err := fl.FailedLogOn(ctx, p, sha)
	if err != nil {
		s.logFor(p.Name, "", "").WarnContext(ctx, "sched: failed log of the base head unreadable; the fix task says so",
			"sha", sha, "err", err)
		return digest.Unreadable(err)
	}
	return digest.Parse(raw)
}

// recordFailingTests reports each failing test of d once per task to the suspect-test table, which queues a fix
// task carrying the digest when unrelated tasks name the same test (BR-2, GH-21).
func (s *Scheduler) recordFailingTests(ctx context.Context, p config.Project, run model.Run, d digest.Digest) error {
	tests := d.Tests()
	if len(tests) == 0 {
		return nil
	}
	text := d.Render(digest.MaxBytes)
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
			fix, err := queueSuspectFix(ctx, tx, p, run, key, text)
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
