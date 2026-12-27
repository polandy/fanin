package review

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/headless"
)

// recordUsage books the review's tokens as one ledger row, counts only, never the review's text. Without a reading
// the row is a missing one; a review that never started the model has a zero, not missing usage and books nothing.
func (r *Reviewer) recordUsage(ctx context.Context, req Request, kind model.ReviewKind, u headless.Usage) error {
	if u.Total() == 0 && !u.Missing {
		return nil
	}
	rec := model.TokenUsage{Project: req.Project, TaskID: req.TaskID, RunID: req.RunID, Model: r.cfg.Model,
		Phase: model.PhaseReview, Label: fmt.Sprintf("review of %s#%d (%s)", req.Repo, req.Number, kind),
		TokenCount: model.TokenCount{Input: int64(u.Input), CacheCreation: int64(u.CacheCreation),
			CacheRead: int64(u.CacheRead), Output: int64(u.Output)}}
	if u.Missing {
		rec.Missing = 1
	}
	if err := r.events.RecordUsage(context.WithoutCancel(ctx), rec); err != nil {
		return fmt.Errorf("review: record the usage of %s#%d: %w", req.Repo, req.Number, err)
	}
	return nil
}

// addUsage sums two tries; the sum is missing only when neither try gave a reading.
func addUsage(a, b headless.Usage) headless.Usage {
	sum := headless.Usage{Input: a.Input + b.Input, Output: a.Output + b.Output,
		CacheCreation: a.CacheCreation + b.CacheCreation, CacheRead: a.CacheRead + b.CacheRead}
	sum.Missing = sum.Total() == 0 && (a.Missing || b.Missing)
	return sum
}
