package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/polandy/fanin/internal/cli"
)

const (
	verifyCmd  = "verify"
	verifyInit = "init"
)

const verifyUsage = "verify needs an action: fanin verify init <project> [--app NAME]"

func init() {
	register(Command{
		Name:    verifyCmd,
		Summary: "queue the one-time verify skill setup of a project: verify init <project> [--app NAME]",
		Run:     runVerify,
	})
}

// runVerify runs fanin verify init PROJECT [--app NAME] (SCENARIOS VF-21, VF-23).
func runVerify(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 || args[0] != verifyInit {
		return cli.Usagef("%s", verifyUsage)
	}
	fs := flag.NewFlagSet("verify init", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	app := fs.String("app", "", "app whose verify skill to write; default: the app of verify_run.skill")
	// The project comes first, so flags after it need a second parse.
	rest := args[1:]
	if len(rest) == 0 {
		return cli.Usagef("verify init needs a project: %s", verifyUsage)
	}
	project := rest[0]
	if err := fs.Parse(rest[1:]); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("verify init takes one project: %s", verifyUsage)
	}
	c, err := daemonClient(g, "verify init")
	if err != nil {
		return err
	}
	t, err := c.VerifyInit(ctx, project, *app)
	if err != nil {
		return fmt.Errorf("verify init %s: %w", project, err)
	}
	out.Println(t.ID)
	return nil
}
