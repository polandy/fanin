package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

func init() {
	register(Command{
		Name:    "pause",
		Summary: "stop a project before its next worker: pause <project> [--for DURATION]",
		Run:     runPause,
	})
	register(Command{
		Name:    "resume",
		Summary: "clear the pause of a project: resume <project>",
		Run: func(ctx context.Context, g Globals, out cli.Output, args []string) error {
			return runProjectCommand(ctx, g, out, args, "resume", (*client.Client).Resume)
		},
	})
}

// runPause runs fanin pause <project> [--for DURATION]: with --for the project resumes by itself (SCENARIOS FP-13).
func runPause(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "pause needs exactly one project: fanin pause <project> [--for DURATION, e.g. 2h]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	fs := flag.NewFlagSet("pause", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	span := fs.Duration("for", 0, "resume the project by itself after this long")
	if err := fs.Parse(args[1:]); err != nil {
		return cli.Usagef("%v; %s", err, usage)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	forSet := false
	fs.Visit(func(f *flag.Flag) { forSet = forSet || f.Name == "for" })
	if forSet && *span <= 0 {
		return cli.Usagef("pause --for %s is no duration above zero; use e.g. --for 2h or --for 90m", *span)
	}
	if !forSet {
		return runProjectCommand(ctx, g, out, args[:1], "pause", (*client.Client).Pause)
	}
	return runProjectCommand(ctx, g, out, args[:1], "pause", func(c *client.Client, ctx context.Context, p string) (wire.Ack, error) {
		return c.PauseFor(ctx, p, *span)
	})
}

func runProjectCommand(ctx context.Context, g Globals, out cli.Output, args []string, name string,
	call func(*client.Client, context.Context, string) (wire.Ack, error)) error {
	if len(args) != 1 {
		return cli.Usagef("%s needs exactly one project: fanin %s <project>", name, name)
	}
	c, err := daemonClient(g, name)
	if err != nil {
		return err
	}
	ack, err := call(c, ctx, args[0])
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	out.Println(args[0] + ": " + ack.Detail)
	return nil
}
