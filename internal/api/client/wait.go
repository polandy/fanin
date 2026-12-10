package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"syscall"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
)

const (
	// waitRetryFirst is the first backoff after a dropped wait.
	waitRetryFirst = 500 * time.Millisecond
	// waitRetryMax caps the doubling backoff between reconnects.
	waitRetryMax = 10 * time.Second
)

// WaitReconnect is Wait that survives a fanind restart (SCENARIOS WA-8): a dropped connection, an EOF or a 5xx
// reconnects with the same cursor after a doubling backoff timed by clk. A refused connection is retried only once
// fanind was reached. It ends on an event, a 4xx, any other error, or the end of ctx.
func (c *Client) WaitReconnect(ctx context.Context, clk clock.Clock, owner bool, after int64) (wire.Event, error) {
	backoff := waitRetryFirst
	reached := false
	for {
		ev, err := c.Wait(ctx, owner, after)
		if err == nil {
			return ev, nil
		}
		if ctx.Err() != nil {
			return wire.Event{}, fmt.Errorf("api: wait after %d: %w", after, ctx.Err())
		}
		refused := errors.Is(err, syscall.ECONNREFUSED)
		if refused && !reached || !refused && !dropped(err) {
			return wire.Event{}, err
		}
		reached = reached || !refused
		select {
		case <-ctx.Done():
			return wire.Event{}, fmt.Errorf("api: wait after %d: %w (reconnecting after: %w)", after, ctx.Err(), err)
		case <-clk.After(backoff):
		}
		backoff = min(backoff*2, waitRetryMax)
	}
}

// dropped reports whether err is a lost connection or a server-side failure worth a reconnect.
func dropped(err error) bool {
	if apiErr, ok := errors.AsType[*Error](err); ok {
		return apiErr.Status >= http.StatusInternalServerError
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}
