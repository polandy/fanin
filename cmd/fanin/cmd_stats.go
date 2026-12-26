package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// The stats command and its actions.
const (
	statsCmd       = "stats"
	statsRebuild   = "rebuild"
	statsBreakdown = "breakdown"
	statsAfterWins = "after-windows"
	statsLessons   = "lessons"
)

const statsUsage = "stats needs an action: fanin stats rebuild, fanin stats report [--range 7d] [--project " +
	"P], or fanin stats breakdown [--metric M] [--by " +
	"project|model|size|class|limit|kind|cause|found_by][--range R] [--project P], or fanin " +
	"stats after-windows [--project P] [--since 14d], fanin stats learn [--project P], fanin " +
	"stats causes [--range 7d] [--project P], or fanin stats lessons [--project P]"

func init() {
	register(Command{
		Name: statsCmd,
		Summary: "rebuild the metrics facts from the event log and the ledger, or break a measure down by project or kind: " +
			"stats rebuild | stats breakdown | stats after-windows | stats learn | stats causes | stats lessons; stats report prints the weekly report",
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
	case statsAfterWins:
		return runStatsAfterWindows(ctx, g, out, args[1:])
	case statsCauses:
		return runStatsCauses(ctx, g, out, args[1:])
	case statsLearn:
		return runStatsLearn(ctx, g, out, args[1:])
	case statsLessons:
		return runLessonsList(ctx, g, out, statsCmd+" "+statsLessons, args[1:])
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
	metric := fs.String("metric", string(model.MeasureOwnerInterventions), "the measure to break down")
	by := fs.String("by", string(model.DimProject), "the dimension to group by")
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

// runStatsAfterWindows prints the overlap window of every after-edge and the sums per project.
func runStatsAfterWindows(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("stats after-windows", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "only this project")
	since := fs.String("since", "", "only parents merged within this span, e.g. 14d or 36h (default 14d)")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("stats after-windows takes no argument: %s", statsUsage)
	}
	c, err := daemonClient(g, statsCmd)
	if err != nil {
		return err
	}
	a, err := c.StatsAfterWindows(ctx, *project, *since)
	if err != nil {
		return fmt.Errorf("stats after-windows: %w", err)
	}
	if len(a.Edges) == 0 {
		out.Println("no after-edge whose parent merged in the span")
		return nil
	}
	secs := func(n int64) time.Duration { return time.Duration(n) * time.Second }
	for _, p := range a.Projects {
		out.Printf("%s: %d edges, %d with a window; gross %s, uncovered %s; head unchanged: gross %s, uncovered %s\n",
			p.Project, p.Edges, p.Windows, secs(p.GrossSeconds), secs(p.UncoveredSeconds),
			secs(p.UnchangedGrossSeconds), secs(p.UnchangedUncoveredSeconds))
	}
	for _, e := range a.Edges {
		if e.Status != string(model.AfterEdgeMerged) {
			out.Printf("  %s: %s after %s, %s\n", e.Project, e.Child, e.Parent, e.Status)
			continue
		}
		head := "head unchanged"
		if e.HeadChanged {
			head = "head changed"
		}
		out.Printf("  %s: %s after %s, window %s, covered %s, %s, other ready %s, lane free %s\n", e.Project, e.Child,
			e.Parent, secs(e.WindowSeconds), secs(e.CoveredSeconds), head, yesNo(e.OtherReady), yesNo(e.LaneFree))
	}
	return nil
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
