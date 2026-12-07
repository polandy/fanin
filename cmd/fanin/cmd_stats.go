package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/cli"
)

// The stats command and its one action.
const (
	statsCmd     = "stats"
	statsRebuild = "rebuild"
)

const statsUsage = "stats needs an action: fanin stats rebuild | fanin stats report [--range 7d] [--project name]"

func init() {
	register(Command{
		Name:    statsCmd,
		Summary: "metrics: stats rebuild re-derives the facts from the event log and the ledger; stats report [--range 7d] [--project p] prints the weekly report",
		Run:     runStats,
	})
}

func runStats(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 {
		return cli.Usagef("%s", statsUsage)
	}
	if args[0] == statsReport {
		return runStatsReport(ctx, g, out, args[1:])
	}
	if len(args) != 1 || args[0] != statsRebuild {
		return cli.Usagef("%s", statsUsage)
	}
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
