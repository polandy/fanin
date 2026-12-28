package verify

import (
	"context"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/safego"
)

// refused is why no further step of the tier may start: ErrRunEnded once its run ended, else drain.ErrDraining once
// the drain holds verify runs (SCENARIOS RP-53). A step that runs is never asked this, so it ends by itself and keeps
// its verdict.
func (c *tier) refused() error {
	if _, ended := c.end.ended(); ended {
		return c.end.err()
	}
	if isClosed(c.held) {
		return drain.ErrDraining
	}
	return nil
}

// untilStopped is ctx that also ends when the tier's run ended or the drain holds verify runs; stop releases it.
func (s *Service) untilStopped(ctx context.Context, c *tier) (context.Context, context.CancelFunc) {
	wait, stop := s.untilEnd(ctx, c)
	if c.held == nil {
		return wait, stop
	}
	safego.Go(wait, s.d.Log, func(wait context.Context) {
		select {
		case <-c.held:
			stop()
		case <-wait.Done():
		}
	})
	return wait, stop
}

// isClosed reports whether c is closed; a nil c never is.
func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
