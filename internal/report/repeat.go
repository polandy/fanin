package report

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// ErrRepeatPending is a blocked report for the drain while fanind still repeats the run's verify or push
// (SCENARIOS RP-61).
var ErrRepeatPending = errors.New("report: blocked refused, fanind repeats your fanin_verify or fanin_push after its " +
	"restart and sends the result to this pane; wait for it and do not report blocked for the drain")

// refuseWhileRepeat is ErrRepeatPending for a blocked report of the current run that names no owner input while a
// drain repeat of the run is stored; any other report, and a stale run or token, go on to Report's own checks.
func (s *Service) refuseWhileRepeat(ctx context.Context, id model.RunID, token string, res model.Result) error {
	if res.Kind != model.ResultBlocked || res.Reason == model.ReasonNeedsSecret ||
		res.Reason == model.ReasonNeedsDecision {
		return nil
	}
	if !s.isCurrent(ctx, id, token) {
		return nil
	}
	has, err := s.st.HasRepeat(ctx, id)
	if err != nil {
		return fmt.Errorf("report: %w", err)
	}
	if has {
		return fmt.Errorf("%w (run %q)", ErrRepeatPending, id)
	}
	return nil
}

// isCurrent says whether the token names the run's current attempt; Report's transaction answers any refusal.
func (s *Service) isCurrent(ctx context.Context, id model.RunID, token string) bool {
	_, _, err := s.Current(ctx, id, token)
	return err == nil
}
