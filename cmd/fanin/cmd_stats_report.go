package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// The report action and its layout (SCENARIOS SF-37).
const (
	statsReport      = "report"
	reportTimeLayout = "2006-01-02 15:04"
	reportNone       = "-"
	reportAllProject = "all projects"
	reportByProject  = "project"
	reportByModel    = "model"
	reportColGap     = "  "
	reportMega       = 1e6
	reportKilo       = 1e3
	reportPercent    = 100
)

const statsReportUsage = "stats report takes only --range and --project: fanin stats report [--range 7d] [--project name]"

// reportGapHints say what a data gap means and how to fix it, by gap kind.
var reportGapHints = map[string]string{
	"stale_facts":     "facts derived by an older version; fanin stats rebuild re-derives them",
	"events_behind":   "the facts lag the event log; fanin stats rebuild re-derives them",
	"legacy_facts":    "facts read from event text, not typed attributes",
	"unpriced_tokens": "ledger rows without a price; their USD equivalent is missing",
	"no_capacity":     "hours without a recorded slot capacity; utilisation skips them",
	"no_prices":       "no ledger row has a list price, so USD figures are missing or $0; check prices in fanin.yaml",
	"busy_unknown":    "the busy time of the workers is not recorded, so slot utilisation shows 0%",
}

func runStatsReport(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet(statsCmd+" "+statsReport, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rng := fs.String("range", string(model.DefaultRange), "rolling window the report covers")
	project := fs.String("project", "", "narrow the report to one project")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return cli.Usagef("%s", statsReportUsage)
	}
	c, err := daemonClient(g, statsCmd)
	if err != nil {
		return err
	}
	text, err := buildStatsReport(ctx, c, *rng, *project)
	if err != nil {
		return fmt.Errorf("stats report: %w", err)
	}
	out.Printf("%s", text)
	return nil
}

// buildStatsReport reads the stats API and renders the report; the same answers give the same bytes.
func buildStatsReport(ctx context.Context, c *client.Client, rng, project string) (string, error) {
	sum, err := c.StatsSummary(ctx, rng, project)
	if err != nil {
		return "", err
	}
	merged, err := c.StatsBreakdown(ctx, string(model.MeasureMerged), reportByProject, rng, project)
	if err != nil {
		return "", err
	}
	models, err := c.StatsBreakdown(ctx, string(model.MeasureTokens), reportByModel, rng, project)
	if err != nil {
		return "", err
	}
	loss, err := c.StatsCacheLoss(ctx, rng, project)
	if err != nil {
		return "", err
	}
	cost, err := c.StatsTokenCost(ctx, rng, project)
	if err != nil {
		return "", err
	}
	paid, err := c.StatsCost(ctx, rng, project)
	if err != nil {
		return "", err
	}
	causes, err := c.StatsBreakdown(ctx, string(model.MeasureOwnerTouches), string(model.DimCause), rng, project)
	if err != nil {
		return "", err
	}
	health, err := c.StatsHealth(ctx)
	if err != nil {
		return "", err
	}
	recurring, recurringErr := c.StatsCauses(ctx, rng, project)
	return renderStatsReport(sum, merged, models, causes, cost, loss, health) + "\n" + renderCost(paid) + "\n" +
		renderCauseBlock(recurring, recurringErr), nil
}

func renderStatsReport(sum wire.StatsSummary, merged, models, causes wire.StatsBreakdown, cost wire.StatsTokenCost, loss wire.StatsCacheLoss, health wire.StatsHealth) string {
	var b strings.Builder
	scope := reportAllProject
	if sum.Project != "" {
		scope = "project " + sum.Project
	}
	fmt.Fprintf(&b, "fanin report %s to %s UTC (%s), %s\n\n", sum.From.UTC().Format(reportTimeLayout),
		sum.To.UTC().Format(reportTimeLayout), sum.Range, scope)
	fmt.Fprintf(&b, "%s\n\n", sleLine(sum.SLE))
	rows := [][]string{{"Metric", "Value", "Previous", "Change", "Target", "Status", "Samples"}}
	for _, m := range sum.Metrics {
		rows = append(rows, []string{m.Metric, fmtValue(m.Unit, m.Value, m.USDEq), fmtValue(m.Unit, m.Previous, nil),
			fmtChange(m.Change), fmtTarget(m), m.Status, fmt.Sprint(m.Samples)})
	}
	b.WriteString(table(rows, ""))
	if sum.Project == "" {
		b.WriteString("\nMerged per project\n")
		writeGroups(&b, merged)
	}
	b.WriteString("\nTokens per model\n")
	writeGroups(&b, models)
	b.WriteString("\n" + touchLine(sum, causes) + "\n")
	b.WriteString("\n" + renderTokenCost(cost))
	b.WriteString("\n" + renderCacheLoss(loss))
	b.WriteString("\n" + gapsLine(health.Gaps) + "\n")
	return b.String()
}

// renderTokenCost is the report section of the tokens per merged PR and the opus merges a sonnet likely solves
// (SCENARIOS SF-48 to SF-50).
func renderTokenCost(c wire.StatsTokenCost) string {
	var b strings.Builder
	b.WriteString("Tokens per merged PR (all runs of the task)\n")
	rows := [][]string{{"Group", "PRs", "Total", "Median", "P90"}}
	add := func(name string, prs int, total int64, median, p90 float64) {
		rows = append(rows, []string{name, fmt.Sprint(prs), fmtTokens(float64(total)), fmtTokens(median), fmtTokens(p90)})
	}
	add("all", c.Overall.PRs, c.Overall.Total, c.Overall.Median, c.Overall.P90)
	for _, g := range c.ByProject {
		add(reportByProject+" "+g.Key, g.PRs, g.Total, g.Median, g.P90)
	}
	for _, g := range c.ByModel {
		add(reportByModel+" "+g.Key, g.PRs, g.Total, g.Median, g.P90)
	}
	b.WriteString(table(rows, "  "))
	if c.NoTokens > 0 {
		fmt.Fprintf(&b, "  %d merged without token data, left out\n", c.NoTokens)
	}
	fmt.Fprintf(&b, "Likely solvable by sonnet (opus, no fix round, diff of at most %d lines)\n", c.SonnetMaxDiffLines)
	if len(c.Candidates) == 0 {
		b.WriteString("  none\n")
	}
	for _, k := range c.Candidates {
		fmt.Fprintf(&b, "  %s %s %s: %s tokens, %d lines\n", k.Project, k.TaskID, k.Model, fmtTokens(float64(k.Tokens)), k.DiffLines)
	}
	return b.String()
}

// renderCacheLoss is the report section of the runs that lost the prompt cache while waiting (SCENARIOS SF-47).
func renderCacheLoss(l wire.StatsCacheLoss) string {
	head := "Prompt cache lost while waiting\n"
	if l.RunsLost == 0 {
		return head + "  none\n"
	}
	kinds := slices.Sorted(maps.Keys(l.ByKind))
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		parts = append(parts, fmt.Sprintf("%s %d", k, l.ByKind[k]))
	}
	line := fmt.Sprintf("  %d of %d runs with idle waits outlived the cache TTL: %d lost waits (%s), about $%.2f extra",
		l.RunsLost, l.RunsWithWaits, l.Lost, strings.Join(parts, ", "), l.USDEq)
	if l.Unpriced > 0 {
		line += fmt.Sprintf(", %d unpriced", l.Unpriced)
	}
	return head + line + "\n"
}

func writeGroups(b *strings.Builder, bd wire.StatsBreakdown) {
	if len(bd.Groups) == 0 {
		b.WriteString("  " + reportNone + "\n")
		return
	}
	var rows [][]string
	for _, g := range bd.Groups {
		rows = append(rows, []string{g.Key, fmtValue(bd.Unit, g.Value, g.USDEq)})
	}
	b.WriteString(table(rows, "  "))
}

// table aligns rows into columns separated by reportColGap; the last column is not padded.
func table(rows [][]string, indent string) string {
	var widths []int
	for _, r := range rows {
		for i, c := range r {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], len(c))
		}
	}
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(indent)
		for i, c := range r {
			if i == len(r)-1 {
				b.WriteString(c)
				break
			}
			b.WriteString(c + strings.Repeat(" ", widths[i]-len(c)) + reportColGap)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func sleLine(s wire.StatsSLE) string {
	p := fmt.Sprintf("p%d", int(math.Round(s.Percentile*reportPercent)))
	if s.TargetSeconds == nil {
		return fmt.Sprintf("Cycle time SLE: %s has no target", p)
	}
	verdict := "unknown"
	if s.Met != nil {
		verdict = map[bool]string{true: "met", false: "missed"}[*s.Met]
	}
	line := fmt.Sprintf("Cycle time SLE: %s %s against %s, %s", p, fmtValue(string(model.UnitSeconds), s.ObservedSeconds, nil),
		fmtValue(string(model.UnitSeconds), s.TargetSeconds, nil), verdict)
	if s.WithinTarget != nil {
		line += fmt.Sprintf("; %s of %d merged within the target", fmtValue(string(model.UnitRatio), s.WithinTarget, nil), s.Samples)
	}
	return line
}

// touchLine is the report line of the touches by anyone who is not fanin: their count, the touch-free share of the merges and the causes
// (SCENARIOS SF-61).
func touchLine(sum wire.StatsSummary, causes wire.StatsBreakdown) string {
	var free, touches wire.StatsMetric
	for _, m := range sum.Metrics {
		switch model.Measure(m.Metric) {
		case model.MeasureTouchFree:
			free = m
		case model.MeasureOwnerTouches:
			touches = m
		}
	}
	line := fmt.Sprintf("Owner touches: %s, touch-free merges %s", fmtValue(touches.Unit, touches.Value, nil),
		fmtValue(free.Unit, free.Value, nil))
	parts := make([]string, 0, len(causes.Groups))
	for _, g := range causes.Groups {
		parts = append(parts, g.Key+" "+fmtValue(causes.Unit, g.Value, nil))
	}
	if len(parts) > 0 {
		line += "; by cause: " + strings.Join(parts, ", ")
	}
	return line
}

func gapsLine(gaps []wire.StatsGap) string {
	var parts []string
	for _, g := range gaps {
		if g.Count > 0 {
			parts = append(parts, fmt.Sprintf("%s %d (%s)", g.Kind, g.Count, reportGapHints[g.Kind]))
		}
	}
	if len(parts) == 0 {
		return "Data gaps: none"
	}
	return "Data gaps: " + strings.Join(parts, "; ")
}

// fmtValue renders v by unit; a token value leads with its USD list-price equivalent when there is one.
func fmtValue(unit string, v, usd *float64) string {
	if v == nil {
		return reportNone
	}
	switch model.Unit(unit) {
	case model.UnitSeconds:
		return fmtDuration(*v)
	case model.UnitRatio:
		return fmt.Sprintf("%.0f%%", *v*reportPercent)
	case model.UnitTokens:
		if usd != nil {
			return fmt.Sprintf("$%.2f (%s)", *usd, fmtTokens(*v))
		}
		return fmtTokens(*v)
	case model.UnitSlots:
		return fmt.Sprintf("%.1f", *v)
	default:
		return fmt.Sprintf("%.0f", *v)
	}
}

func fmtTokens(v float64) string {
	switch {
	case v >= reportMega:
		return fmt.Sprintf("%.2fM", v/reportMega)
	case v >= reportKilo:
		return fmt.Sprintf("%.1fk", v/reportKilo)
	}
	return fmt.Sprintf("%.0f", v)
}

func fmtDuration(sec float64) string {
	s := int64(math.Round(sec))
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s%3600/60)
}

func fmtChange(c *float64) string {
	if c == nil {
		return reportNone
	}
	return fmt.Sprintf("%+.0f%%", *c*reportPercent)
}

func fmtTarget(m wire.StatsMetric) string {
	f := func(v *float64) string { return fmtValue(m.Unit, v, nil) }
	switch {
	case m.TargetMin != nil && m.TargetMax != nil:
		return f(m.TargetMin) + "-" + f(m.TargetMax)
	case m.TargetMax != nil:
		return "<= " + f(m.TargetMax)
	case m.TargetMin != nil:
		return ">= " + f(m.TargetMin)
	}
	return reportNone
}
