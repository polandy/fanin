package review

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
)

// WithClock sets the clock the waits between re-reads of a finished run's comments use; without one they are read once.
func WithClock(c clock.Clock) Option { return func(r *Reviewer) { r.clock = c } }

// commentsAfter reads the PR's comments after a run, again after each of github.MergeRetryDelays while the forge is
// unreachable, so a finished review is not paid for twice (SCENARIOS GH-112).
func (r *Reviewer) commentsAfter(ctx context.Context, req Request) ([]forge.Comment, error) {
	for attempt := 0; ; attempt++ {
		comments, err := r.forge.Comments(ctx, req.Repo, req.Number)
		if err == nil || r.clock == nil || !forge.Transient(err) || attempt == len(github.MergeRetryDelays) {
			return comments, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: waiting to read again: %w", ctx.Err(), err)
		case <-r.clock.After(github.MergeRetryDelays[attempt]):
		}
	}
}
