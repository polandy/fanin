package github

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

// budgetResources are the rate_limit resources the budget report names.
var budgetResources = []string{"core", "graphql"}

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
	argv := []string{Program, "api", "rate_limit"}
	res, err := c.runner.Run(ctx, Authed(runtime.Cmd{Argv: argv, Timeout: runtime.ForgeTimeout}, c.token))
	if err != nil {
		c.log.Debug("forge: budget not read", "err", forge.RedactError(err))
		return
	}
	var doc struct {
		Resources map[string]struct {
			Limit     int   `json:"limit"`
			Remaining int   `json:"remaining"`
			Reset     int64 `json:"reset"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(res.Stdout, &doc); err != nil {
		c.log.Debug("forge: budget unreadable", "err", err)
		return
	}
	attrs := []slog.Attr{}
	for _, name := range budgetResources {
		if r, ok := doc.Resources[name]; ok {
			attrs = append(attrs, slog.Int(name+"_remaining", r.Remaining), slog.Time(name+"_reset", time.Unix(r.Reset, 0).UTC()))
		}
	}
	counts := c.calls.take()
	for _, op := range slices.Sorted(maps.Keys(counts)) {
		attrs = append(attrs, slog.Int(op, counts[op]))
	}
	c.log.LogAttrs(ctx, slog.LevelInfo, forge.CallCountLog, attrs...)
	for _, name := range budgetResources {
		if r, ok := doc.Resources[name]; ok && r.Remaining < forge.BudgetLowThreshold {
			c.log.Warn(forge.BudgetLowLog, "resource", name, "remaining", r.Remaining, "limit", r.Limit)
		}
	}
}
