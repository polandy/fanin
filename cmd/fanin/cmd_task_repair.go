package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/cli"
)

// runTaskRepair confirms the repair an undriven task names (SCENARIOS WD-30).
func runTaskRepair(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) != 1 {
		return cli.Usagef("task repair needs exactly one task: fanin task repair <task>")
	}
	c, err := daemonClient(g, cmdTask)
	if err != nil {
		return err
	}
	ack, err := c.RepairTask(ctx, args[0])
	if err != nil {
		return fmt.Errorf("task repair %s: %w", args[0], err)
	}
	out.Println(args[0] + ": " + ack.Detail)
	return nil
}
