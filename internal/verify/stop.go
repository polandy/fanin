package verify

import (
	"context"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/safego"
)

// stopped is why the tier must stop at once: ErrRunEnded once its run ended, else drain.ErrInterrupted once the hold
// reached its limit. A step that ended is asked only this, so its verdict stands in a hold that was not cut.
func (c *tier) stopped() error {
	if _, ended := c.end.ended(); ended {
		return c.end.err()
	}
	if isClosed(c.cut) {
		return drain.ErrInterrupted
	}
	return nil
}

// refused is why no further step of the tier may start: stopped first, then drain.ErrDraining once the drain holds
// verify runs (SCENARIOS RP-53).
func (c *tier) refused() error {
	if err := c.stopped(); err != nil {
		return err
	}
	if isClosed(c.held) {
		return drain.ErrDraining
	}
	return nil
}

// untilStopped is ctx that also ends when the tier's run ended, the drain holds verify runs or cuts them; stop
// releases it.
func (s *Service) untilStopped(ctx context.Context, c *tier) (context.Context, context.CancelFunc) {
	wait, stop := context.WithCancel(ctx)
	if c.end == nil && c.held == nil && c.cut == nil {
		return wait, stop
	}
	safego.Go(wait, s.d.Log, func(wait context.Context) {
		select {
		case <-c.end.Done():
			stop()
		case <-c.held:
			stop()
		case <-c.cut:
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
