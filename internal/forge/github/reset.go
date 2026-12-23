package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// resetNotReadLog is the warning of a primary limit whose reset could not be read.
const resetNotReadLog = "forge: rate limit reset not read, waiting the default"

var (
	errNoResourceUsedUp = errors.New("no resource is used up")
	errResetNotAhead    = errors.New("the reset is not after now")
)

// primaryWait is when a primary limit lifts and whether the forge named that reset. A retry-after is a guess; a
// reset comes from gh's answer, else from rate_limit, else the default wait stands in (SCENARIOS GH-103).
func (c *Client) primaryWait(ctx context.Context, stderr string) (until time.Time, known bool) {
	if _, advised := retryAfter(stderr); advised {
		return c.clock.Now().Add(rateLimitWait(stderr, c.clock.Now())), false
	}
	at, ok := headerReset(stderr)
	if !ok || !at.After(c.clock.Now()) {
		at, ok = c.primaryReset(ctx)
	}
	if !ok {
		return c.clock.Now().Add(forge.RateLimitDefaultWait), false
	}
	if latest := c.clock.Now().Add(forge.PrimaryResetMaxWait); at.After(latest) {
		at = latest
	}
	return at, true
}

// primaryReset is the latest reset of the used-up resources; a failed read is logged and reports false.
func (c *Client) primaryReset(ctx context.Context) (time.Time, bool) {
	at, err := c.usedUpReset(ctx)
	if err != nil {
		c.log.WarnContext(ctx, resetNotReadLog, "reason", forge.RedactError(err))
		return time.Time{}, false
	}
	return at, true
}

func (c *Client) usedUpReset(ctx context.Context) (time.Time, error) {
	out, err := c.rateLimit(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("gh api rate_limit: %w", err)
	}
	var doc rateLimitDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		return time.Time{}, fmt.Errorf("gh api rate_limit: %w", err)
	}
	var latest int64
	used := false
	for _, name := range budgetResources {
		if r, ok := doc.Resources[name]; ok && r.Remaining == 0 {
			used, latest = true, max(latest, r.Reset)
		}
	}
	if !used {
		return time.Time{}, errNoResourceUsedUp
	}
	at := time.Unix(latest, 0)
	if !at.After(c.clock.Now()) {
		return time.Time{}, errResetNotAhead
	}
	return at, nil
}
