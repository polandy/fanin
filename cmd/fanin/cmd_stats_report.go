package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math"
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
	reportUseAll     = "all"
	reportUseProject = "project "
	reportUseModel   = "model "
)

const statsReportUsage = "stats report takes only --range and --project: fanin stats report [--range 7d] [--project name]"

// reportGapHints say what a data gap means and how to fix it, by gap kind.
var reportGapHints = map[string]string{
	"stale_facts":     "facts derived by an older version; fanin stats rebuild re-derives them",
	"events_behind":   "the facts lag the event log; fanin stats rebuild re-derives them",
	"legacy_facts":    "facts read from event text, not typed attributes",
	"unpriced_tokens": "ledger rows without a price; their USD equivalent is missing",
	"no_capacity":     "hours without a recorded slot capacity; utilisation skips them",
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
	use, err := c.StatsTokenUse(ctx, rng, project)
	if err != nil {
		return "", err
	}
	health, err := c.StatsHealth(ctx)
	if err != nil {
		return "", err
	}
	return renderStatsReport(sum, merged, models, use, health), nil
}

func renderStatsReport(sum wire.StatsSummary, merged, models wire.StatsBreakdown, use wire.StatsTokenUse, health wire.StatsHealth) string {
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
	writeTokenUse(&b, use, sum.Project == "")
	b.WriteString("\n" + gapsLine(health.Gaps) + "\n")
	return b.String()
}

// writeTokenUse renders the token use per merged PR and the sonnet candidates (SCENARIOS SF-45).
func writeTokenUse(b *strings.Builder, use wire.StatsTokenUse, withProjects bool) {
	rows := [][]string{{"Group", "PRs", "With tokens", "Total", "p50", "p90"}}
	add := func(label string, g wire.StatsTokenGroup) {
		rows = append(rows, []string{label, fmt.Sprint(g.Merged), fmt.Sprint(g.WithTokens), fmtTokens(float64(g.Total)),
			fmtTokenSample(g.P50), fmtTokenSample(g.P90)})
	}
	add(reportUseAll, use.All)
	if withProjects {
		for _, g := range use.Projects {
			add(reportUseProject+g.Key, g)
		}
	}
	for _, g := range use.Models {
		add(reportUseModel+g.Key, g)
	}
	b.WriteString("\nTokens per merged PR\n" + table(rows, "  "))
	fmt.Fprintf(b, "\nLikely solvable by sonnet (opus, no fix round, diff <= %d lines)\n", use.SonnetMaxDiffLines)
	if len(use.Candidates) == 0 {
		b.WriteString("  " + reportNone + "\n")
		return
	}
	var cands [][]string
	for _, c := range use.Candidates {
		cands = append(cands, []string{c.TaskID, c.Project, c.Model, fmt.Sprintf("%d lines", c.DiffLines),
			fmtTokens(float64(c.Tokens))})
	}
	b.WriteString(table(cands, "  "))
}

// fmtTokenSample renders a per-PR token figure; none without a sample.
func fmtTokenSample(v *float64) string {
	if v == nil {
		return reportNone
	}
	return fmtTokens(*v)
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
