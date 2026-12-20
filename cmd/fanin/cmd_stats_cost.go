package main

import (
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
)

// fmtUSD is an amount in USD; "-" when absent.
func fmtUSD(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("$%.2f", *v)
}

// renderCost is the report section of the paid subscription against the API list-price equivalent (SCENARIOS
// SF-56 to SF-58), from the answer of GET /api/v1/stats/cost.
func renderCost(c wire.StatsCost) string {
	var b strings.Builder
	b.WriteString("Cost (paid subscription against the API list-price equivalent)\n")
	api := c.APIUSD
	paid := "no subscription configured"
	if c.PaidUSD != nil {
		paid = fmtUSD(c.PaidUSD)
	}
	value := "-"
	if c.Factor != nil {
		value = fmt.Sprintf("%.1fx what was paid", *c.Factor)
	}
	rows := [][]string{{"Paid (real spend)", paid}, {"API equivalent (hypothetical)", fmtUSD(&api)}, {"Value", value},
		{"Per merged PR", fmt.Sprintf("paid %s, API %s (%d merged)", fmtUSD(c.PaidPerMerge), fmtUSD(c.APIPerMerge),
			c.Merged)}}
	if c.UnpricedRows > 0 {
		rows = append(rows, []string{"Unpriced", fmt.Sprintf("%d rows, %s tokens left out of the API figure",
			c.UnpricedRows, fmtTokens(float64(c.UnpricedTokens)))})
	}
	b.WriteString(table(rows, "  "))
	groups := [][]string{{"Group", "API", "Paid", "Tokens"}}
	for _, g := range c.ByProject {
		groups = append(groups, []string{reportByProject + " " + g.Key, fmtUSD(&g.APIUSD), fmtUSD(g.PaidUSD),
			fmtTokens(float64(g.Tokens))})
	}
	for _, g := range c.ByModel {
		groups = append(groups, []string{reportByModel + " " + g.Key, fmtUSD(&g.APIUSD), fmtUSD(g.PaidUSD),
			fmtTokens(float64(g.Tokens))})
	}
	if len(groups) > 1 {
		b.WriteString(table(groups, "  "))
	}
	b.WriteString("Top tasks by API equivalent\n")
	if len(c.Top) == 0 {
		b.WriteString("  none\n")
	}
	top := [][]string{}
	for _, t := range c.Top {
		outcome := t.Outcome
		if outcome == "" {
			outcome = "open"
		}
		top = append(top, []string{t.Project, t.TaskID, fmtUSD(&t.APIUSD), fmt.Sprintf("%d runs", t.Runs), outcome})
	}
	if len(top) > 0 {
		b.WriteString(table(top, "  "))
	}
	if len(c.Limits) > 0 {
		parts := make([]string, 0, len(c.Limits))
		for _, u := range c.Limits {
			if u.Unknown {
				parts = append(parts, u.Kind+" unknown")
				continue
			}
			ws := make([]string, 0, len(u.Windows))
			for _, w := range u.Windows {
				ws = append(ws, fmt.Sprintf("%s %.0f%%", w.Name, w.UsedPct))
			}
			parts = append(parts, u.Kind+" "+strings.Join(ws, ", "))
		}
		fmt.Fprintf(&b, "Limits now: %s\n", strings.Join(parts, "; "))
	}
	return b.String()
}
