package review

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/headless"
)

// recordUsage books the review's tokens in the ledger; it carries counts only, never the review's text. A review
// whose answer had no usage reading is booked as a missing reading.
func (r *Reviewer) recordUsage(ctx context.Context, req Request, u headless.Usage) error {
	if u.Total() == 0 && !u.Missing {
		return nil
	}
	rec := model.TokenUsage{Project: req.Project, TaskID: req.TaskID, RunID: req.RunID, Model: r.cfg.Model,
		Phase: model.PhaseReview, Label: fmt.Sprintf("review of %s#%d", req.Repo, req.Number),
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

func addUsage(a, b headless.Usage) headless.Usage {
	return headless.Usage{Input: a.Input + b.Input, Output: a.Output + b.Output,
		CacheCreation: a.CacheCreation + b.CacheCreation, CacheRead: a.CacheRead + b.CacheRead,
		Missing: a.Missing || b.Missing}
}
