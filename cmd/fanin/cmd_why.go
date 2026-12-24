package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/cli"
)

func init() {
	register(Command{
		Name:    "why",
		Summary: "name in one sentence what holds a task: why <task>",
		Run:     runWhy,
	})
}

func runWhy(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) != 1 {
		return cli.Usagef("why needs exactly one task: fanin why <task>")
	}
	c, err := daemonClient(g, "why")
	if err != nil {
		return err
	}
	w, err := c.Why(ctx, args[0])
	if err != nil {
		return fmt.Errorf("why %s: %w", args[0], err)
	}
	if w.Gate == nil {
		out.Println(w.Sentence)
		return nil
	}
	out.Printf("%s", renderWhyGate(args[0], w, cliGateClock.Now(), columns(g.Getenv)))
	return nil
}
