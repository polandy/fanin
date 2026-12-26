package github

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

// budgetResources are the rate_limit resources the budget report names.
var budgetResources = []string{"core", "graphql"}

// rateLimitDoc is the answer of gh api rate_limit.
type rateLimitDoc struct {
	Resources map[string]struct {
		Limit     int   `json:"limit"`
		Remaining int   `json:"remaining"`
		Reset     int64 `json:"reset"`
	} `json:"resources"`
}

// rateLimit reads the account's rate limits; the call costs no quota and does not pass the backoff.
func (c *Client) rateLimit(ctx context.Context) ([]byte, error) {
	argv := []string{Program, "api", "rate_limit"}
	res, err := c.runner.Run(ctx, Authed(runtime.Cmd{Argv: argv, Timeout: runtime.ForgeTimeout}, c.token))
	return res.Stdout, err
}

// budgetWatch is the throttle of the budget report.
type budgetWatch struct {
	on   bool
	mu   sync.Mutex
	last time.Time
	seen bool
}

// WithBudgetWatch makes the client read the remaining API points (a free call) after a successful gh call, at most
// once per forge.BudgetCheckInterval, log the remaining points and the gh calls per operation since the last report,
// and log each resource below forge.BudgetLowThreshold.
func WithBudgetWatch() Option { return func(c *Client) { c.budget.on = true } }

// due says whether a report is owed, and marks it taken.
func (b *budgetWatch) due(now time.Time) bool {
	if !b.on {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seen && now.Sub(b.last) < forge.BudgetCheckInterval {
		return false
	}
	b.last, b.seen = now, true
	return true
}

// watchBudget logs the resources whose remaining points are low; a failed read only skips the report.
func (c *Client) watchBudget(ctx context.Context) {
	if !c.budget.due(c.clock.Now()) {
		return
	}
	out, err := c.rateLimit(ctx)
	if err != nil {
		c.log.Debug("forge: budget not read", "err", forge.RedactError(err))
		return
	}
	var doc rateLimitDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		c.log.Debug("forge: budget unreadable", "err", err)
		return
	}
	core, graphql := doc.Resources["core"], doc.Resources["graphql"]
	counts := c.calls.take()
	calls := make([]string, 0, len(counts))
	for _, op := range slices.Sorted(maps.Keys(counts)) {
		calls = append(calls, op+"="+strconv.Itoa(counts[op]))
	}
	c.log.InfoContext(ctx, "forge: API calls", "core_remaining", core.Remaining,
		"core_reset", time.Unix(core.Reset, 0).UTC(), "graphql_remaining", graphql.Remaining,
		"graphql_reset", time.Unix(graphql.Reset, 0).UTC(), "calls", strings.Join(calls, ", "))
	for _, name := range budgetResources {
		if r, ok := doc.Resources[name]; ok && r.Remaining < forge.BudgetLowThreshold {
			c.log.Warn(forge.BudgetLowLog, "resource", name, "remaining", r.Remaining, "limit", r.Limit)
		}
	}
}
