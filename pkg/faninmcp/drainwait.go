package faninmcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// The wait of fanin_verify and fanin_push while fanind drains for a deploy (SCENARIOS AW-73).
const (
	// CodeDraining is the error code of fanind's 503 for a call that would start work while it drains; it is
	// internal/api/wire.CodeDraining.
	CodeDraining = "draining"
	// DrainBudget is the total wait before a call gives the 503 back; it is selfdeploy.DrainLimit, the longest a
	// deploy may keep fanind in drain.
	DrainBudget = time.Hour
	// DrainRound is the wait between two sends while fanind drains.
	DrainRound = 30 * time.Second
	// DrainWaitText is the progress note sent every drainProgressEvery rounds, so the run shows a sign of work.
	DrainWaitText = "waiting: fanind drains for a deploy"
	// drainProgressEvery is how many rounds pass between two progress notes.
	drainProgressEvery = 10
)

// postThroughDrain is post, sent again every DrainRound while fanind answers 503 draining, until another answer,
// ctx's end or DrainBudget; a client without a timer sends once.
func (c *Client) postThroughDrain(ctx context.Context, path string, body, out any) error {
	var waited time.Duration
	var noteErr error // the answer to the last progress note; a lost note does not end the wait
	for round := 1; ; round++ {
		err := c.post(ctx, path, body, out)
		if c.timer == nil || !draining(err) {
			return err
		}
		if waited >= DrainBudget {
			return errors.Join(err, noteErr)
		}
		if round%drainProgressEvery == 0 {
			noteErr = c.Progress(ctx, Progress{Text: DrainWaitText})
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("faninmcp: POST %s: %w (fanind drains: %w)", path, ctx.Err(), err)
		case <-c.timer.After(DrainRound):
		}
		waited += DrainRound
	}
}

// draining reports whether err is fanind's 503 draining.
func draining(err error) bool {
	var apiErr *Error
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusServiceUnavailable && apiErr.Code == CodeDraining
}
