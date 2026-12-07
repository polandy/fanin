package main

import (
	"context"
	"flag"
	"io"
	"os"
	"strings"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/tui"
)

func init() {
	register(Command{
		Name:    subTUI,
		Summary: "open the terminal client: inbox, board, pipeline, hosts, errors (needs a terminal)",
		Run:     runTUI,
	})
}

func runTUI(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	view := fs.String("view", "", "start view: "+strings.Join(tui.ViewNames(), ", ")+" (default inbox)")
	project := fs.String("project", "", "project the lists start filtered to")
	ascii := fs.Bool("ascii", false, "draw with ASCII characters only")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("tui: %v", err)
	}
	if fs.NArg() > 0 {
		return cli.Usagef("tui takes flags only, got %q", fs.Arg(0))
	}
	v, err := tui.ParseView(*view)
	if err != nil {
		return cli.Usagef("%v", err)
	}
	stdin, stdout := out.In, out.Out
	if stdin == nil {
		stdin = os.Stdin
	}
	return tui.Run(ctx, tui.RunOptions{View: v, Project: *project, ASCII: *ascii, Getenv: g.Getenv, In: stdin, Out: stdout})
}

// subTUI is the subcommand name.
const subTUI = "tui"
