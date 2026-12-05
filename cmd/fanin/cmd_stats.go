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

const statsUsage = "stats needs an action: fanin stats rebuild"

func init() {
	register(Command{
		Name:    statsCmd,
		Summary: "rebuild the metrics facts from the event log and the ledger: stats rebuild",
		Run:     runStats,
	})
}

func runStats(ctx context.Context, g Globals, out cli.Output, args []string) error {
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
