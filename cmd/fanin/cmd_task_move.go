package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// runTaskMove moves a queued or paused task within its project's queue (SCENARIOS OA-54).
func runTaskMove(ctx context.Context, g Globals, out cli.Output, args []string) error {
	const usage = "task move needs a task and one of --before <task>, --after <task>, --top, --bottom"
	if len(args) == 0 || len(args[0]) == 0 || args[0][0] == '-' {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet(taskMove, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	before := fs.String(string(model.PlaceBefore), "", "task the moved task goes in front of")
	after := fs.String(string(model.PlaceAfter), "", "task the moved task goes behind")
	top := fs.Bool(string(model.PlaceTop), false, "first in the project's queue")
	bottom := fs.Bool(string(model.PlaceBottom), false, "last in the project's queue")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return cli.Usagef("task move %s: unexpected argument %q; %s", id, fs.Arg(0), usage)
	}
	var place model.Placement
	var ref string
	chosen := 0
	for _, o := range []struct {
		set   bool
		place model.Placement
		ref   string
	}{{*before != "", model.PlaceBefore, *before}, {*after != "", model.PlaceAfter, *after},
		{*top, model.PlaceTop, ""}, {*bottom, model.PlaceBottom, ""}} {
		if o.set {
			chosen++
			place, ref = o.place, o.ref
		}
	}
	if chosen != 1 {
		return cli.Usagef("task move %s: give exactly one placement; %s", id, usage)
	}
	c, err := daemonClient(g, "task move")
	if err != nil {
		return err
	}
	ack, err := c.MoveInQueue(ctx, id, string(place), ref)
	if err != nil {
		return fmt.Errorf("task move %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}
