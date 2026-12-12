package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/polandy/fanin/internal/cli"
)

// Hold actions; add takes the kind of the hold, ci or release.
const (
	holdCmd     = "hold"
	holdLift    = "lift"
	holdAdd     = "add"
	holdFix     = "fix"
	holdCI      = "ci"
	holdRelease = "release"
)

const holdUsage = "hold needs an action: fanin hold lift <hold id> | fanin hold fix <hold id> <task> | fanin hold add ci --project <p> --fix <task> " +
	"[--reason TEXT] | fanin hold add release --project <p> --pr <n> [--reason TEXT]"

func init() {
	register(Command{
		Name: holdCmd,
		Summary: "lift a hold, open a ci or release hold or re-point one: hold lift <id> | hold fix <id> <task> | " +
			"hold add ci --project <p> --fix <task> | hold add release --project <p> --pr <n>",
		Run: runHold,
	})
}

func runHold(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) > 1 && args[0] == holdAdd && args[1] == holdRelease {
		return runHoldAddRelease(ctx, g, out, args[2:])
	}
	if len(args) > 0 && args[0] == holdAdd {
		return runHoldAddCI(ctx, g, out, args[1:])
	}
	if len(args) == 3 && args[0] == holdFix {
		return runHoldFix(ctx, g, out, args[1], args[2])
	}
	if len(args) != 2 || args[0] != holdLift {
		return cli.Usagef("%s", holdUsage)
	}
	c, err := daemonClient(g, holdCmd)
	if err != nil {
		return err
	}
	ack, err := c.LiftHold(ctx, args[1])
	if err != nil {
		return fmt.Errorf("hold lift %s: %w", args[1], err)
	}
	out.Println(args[1] + ": " + ack.Detail)
	return nil
}

// runHoldFix runs fanin hold fix HOLD TASK: the ci hold waits for the merge of TASK (SCENARIOS MG-8).
func runHoldFix(ctx context.Context, g Globals, out cli.Output, hold, task string) error {
	c, err := daemonClient(g, holdCmd)
	if err != nil {
		return err
	}
	ack, err := c.SetHoldFix(ctx, hold, task)
	if err != nil {
		return fmt.Errorf("hold fix %s %s: %w", hold, task, err)
	}
	out.Println(hold + ": " + ack.Detail)
	return nil
}

// runHoldAddCI runs fanin hold add ci --project P --fix TASK [--reason TEXT] (SCENARIOS MG-8).
func runHoldAddCI(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 || args[0] != holdCI {
		return cli.Usagef("hold add needs the kind %s or %s: %s", holdCI, holdRelease, holdUsage)
	}
	fs := flag.NewFlagSet("hold add ci", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "project whose base CI is red")
	fix := fs.String("fix", "", "queued task that fixes the base")
	reason := fs.String("reason", "", "why the base is red")
	if err := fs.Parse(args[1:]); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 || *project == "" || *fix == "" {
		return cli.Usagef("hold add ci needs --project and --fix: %s", holdUsage)
	}
	c, err := daemonClient(g, "hold add")
	if err != nil {
		return err
	}
	ack, err := c.AddCIHold(ctx, *project, *fix, *reason)
	if err != nil {
		return fmt.Errorf("hold add ci on %s: %w", *project, err)
	}
	out.Println(*project + ": " + ack.Detail)
	return nil
}

// runHoldAddRelease runs fanin hold add release --project P --pr N [--reason TEXT]: every other merge of P waits
// until PR N is merged or closed (SCENARIOS MG-31).
func runHoldAddRelease(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("hold add release", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "project whose merges wait for the release")
	pr := fs.Int("pr", 0, "release PR the other merges wait for")
	reason := fs.String("reason", "", "why the project is frozen")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 || *project == "" || *pr <= 0 {
		return cli.Usagef("hold add release needs --project and --pr above 0: %s", holdUsage)
	}
	c, err := daemonClient(g, "hold add")
	if err != nil {
		return err
	}
	ack, err := c.AddReleaseHold(ctx, *project, *pr, *reason)
	if err != nil {
		return fmt.Errorf("hold add release on %s: %w", *project, err)
	}
	out.Println(*project + ": " + ack.Detail)
	return nil
}
