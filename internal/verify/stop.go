package verify

import (
	"context"
	"time"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/safego"
)

// stopped is why the tier must stop: ErrRunEnded once its run ended, else drain.ErrInterrupted once it was cut.
func (c *tier) stopped() error {
	if _, ended := c.end.ended(); ended {
		return c.end.err()
	}
	if isClosed(c.cut) {
		return drain.ErrInterrupted
	}
	return nil
}

// takeLease takes the host lease for a heavy step of c; the end of its run or a cut of the hold ends the wait.
func (s *Service) takeLease(ctx context.Context, c *tier, limit time.Duration) (func(), error) {
	wait, stop := s.untilStopped(ctx, c)
	defer stop()
	return s.d.Leases.Take(wait, s.d.Clock, c.p.Host, c.owner, limit)
}

// detached returns a context for a step with ctx's values that ends only with its cancel, when Stop closes or when
// the drain's cut does.
func (s *Service) detached(ctx context.Context, cut <-chan struct{}) (context.Context, context.CancelFunc) {
	run, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if s.d.Stop != nil || cut != nil {
		safego.Go(run, s.d.Log, func(run context.Context) {
			select {
			case <-s.d.Stop:
				cancel()
			case <-cut:
				cancel()
			case <-run.Done():
			}
		})
	}
	return run, cancel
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
