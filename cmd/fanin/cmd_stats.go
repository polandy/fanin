package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/stats"
)

// The stats command and its actions.
const (
	statsCmd       = "stats"
	statsRebuild   = "rebuild"
	statsBreakdown = "breakdown"
)

const statsUsage = "stats needs an action: fanin stats rebuild, fanin stats report [--range 7d] [--project P], or fanin stats breakdown [--metric M] [--by project|kind] [--range R] [--project P]"

func init() {
	register(Command{
		Name: statsCmd,
		Summary: "rebuild the metrics facts from the event log and the ledger, or break a measure down by project or kind: " +
			"stats rebuild | stats breakdown; stats report prints the weekly report",
		Run: runStats,
	})
}

func runStats(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 {
		return cli.Usagef("%s", statsUsage)
	}
	switch args[0] {
	case statsRebuild:
		if len(args) != 1 {
			return cli.Usagef("%s", statsUsage)
		}
		return runStatsRebuild(ctx, g, out)
	case statsReport:
		return runStatsReport(ctx, g, out, args[1:])
	case statsBreakdown:
		return runStatsBreakdown(ctx, g, out, args[1:])
	}
	return cli.Usagef("%s", statsUsage)
}

func runStatsRebuild(ctx context.Context, g Globals, out cli.Output) error {
	c, err := daemonClient(g, statsCmd)
	if err != nil {
		return err
	}
	ack, err := c.StatsRebuild(ctx)
	if err != nil {
		return fmt.Errorf("stats rebuild: %w", err)
	}
	out.Println(ack.Detail)
	return nil
}

// runStatsBreakdown prints one measure per group of a dimension; the default is the owner interventions per project.
func runStatsBreakdown(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("stats breakdown", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	metric := fs.String("metric", string(stats.MeasureOwnerInterventions), "the measure to break down")
	by := fs.String("by", string(stats.DimProject), "the dimension to group by")
	rng := fs.String("range", "", "the window, e.g. 24h or 7d (default 7d)")
	project := fs.String("project", "", "only this project")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("stats breakdown takes no argument: %s", statsUsage)
	}
	c, err := daemonClient(g, statsCmd)
	if err != nil {
		return err
	}
	b, err := c.StatsBreakdown(ctx, *metric, *by, *rng, *project)
	if err != nil {
		return fmt.Errorf("stats breakdown: %w", err)
	}
	out.Printf("%s by %s over %s (%s)\n", b.Metric, b.By, b.Range, b.Unit)
	for _, grp := range b.Groups {
		val := "-"
		if grp.Value != nil {
			val = fmt.Sprintf("%g", *grp.Value)
		}
		out.Printf("%s %s\n", grp.Key, val)
	}
	return nil
}
