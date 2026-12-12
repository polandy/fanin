package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

// Decision actions.
const (
	decisionCmd       = "decision"
	decisionList      = "list"
	decisionConfirm   = "confirm"
	decisionOverturn  = "overturn"
	decisionUsage     = "decision needs an action: fanin decision list [--open] | fanin decision confirm <id> | fanin decision confirm --all [--project P] | fanin decision overturn <id> --text TEXT"
	decisionNoChosen  = "?"
	decisionListEmpty = "no worker decisions"
	// decisionNoneOpen is what confirm --all says when nothing is open for the project.
	decisionNoneOpen = "no open decisions to confirm"
	// decisionImportant marks a decision the worker flagged for the owner's review first.
	decisionImportant = "IMPORTANT"
)

func init() {
	register(Command{
		Name:    decisionCmd,
		Summary: "review the routine decisions workers took: decision list [--open] | decision confirm <id|--all [--project P]> | decision overturn <id> --text TEXT",
		Run:     runDecision,
	})
}

func runDecision(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 {
		return cli.Usagef("%s", decisionUsage)
	}
	switch args[0] {
	case decisionList:
		return runDecisionList(ctx, g, out, args[1:])
	case decisionConfirm:
		if len(args) > 1 && strings.HasPrefix(args[1], "-") {
			return runDecisionConfirmAll(ctx, g, out, args[1:])
		}
		if len(args) != 2 {
			return cli.Usagef("decision confirm needs exactly one decision or --all: %s", decisionUsage)
		}
		c, err := daemonClient(g, "decision confirm")
		if err != nil {
			return err
		}
		ack, err := c.ConfirmDecision(ctx, args[1])
		if err != nil {
			return fmt.Errorf("decision confirm %s: %w", args[1], err)
		}
		out.Println(args[1] + ": " + ack.Detail)
		return nil
	case decisionOverturn:
		return runDecisionOverturn(ctx, g, out, args[1:])
	}
	return cli.Usagef("%s", decisionUsage)
}

func runDecisionList(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("decision list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	open := fs.Bool("open", false, "only the decisions not reviewed yet")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("decision list takes no argument: %s", decisionUsage)
	}
	c, err := daemonClient(g, "decision list")
	if err != nil {
		return err
	}
	ds, err := c.Decisions(ctx, *open)
	if err != nil {
		return fmt.Errorf("decision list: %w", err)
	}
	if len(ds.Decisions) == 0 {
		out.Println(decisionListEmpty)
		return nil
	}
	for _, d := range ds.Decisions {
		out.Println(decisionLine(d))
	}
	return nil
}

// decisionLine renders one decision on a line, an important one marked: id, state, task, question, chosen option and reason.
func decisionLine(d wire.Decision) string {
	chosen := decisionNoChosen
	if d.Chosen >= 1 && d.Chosen <= len(d.Options) {
		chosen = d.Options[d.Chosen-1].Label
	}
	line := fmt.Sprintf("%s [%s] %s: %s -> %s (%s)", d.ID, d.State, d.TaskID, d.Question, chosen, d.Why)
	if d.Important {
		line = decisionImportant + " " + line
	}
	if d.Text != "" {
		line += "; correction: " + d.Text
	}
	if d.FollowUp != "" {
		line += "; follow-up " + d.FollowUp
	}
	return line
}

func runDecisionOverturn(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("decision overturn", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	text := fs.String("text", "", "the correction: what the worker should have done")
	if len(args) == 0 {
		return cli.Usagef("decision overturn needs a decision id: %s", decisionUsage)
	}
	id := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 || *text == "" {
		return cli.Usagef("decision overturn needs --text: %s", decisionUsage)
	}
	c, err := daemonClient(g, "decision overturn")
	if err != nil {
		return err
	}
	ack, err := c.OverturnDecision(ctx, id, *text)
	if err != nil {
		return fmt.Errorf("decision overturn %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

// runDecisionConfirmAll confirms the open decisions of the project (every project without --project): it reads the
// open list once and sends exactly those ids, so a decision recorded meanwhile stays open. A failed item exits 1.
func runDecisionConfirmAll(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("decision confirm", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	all := fs.Bool("all", false, "confirm every open decision")
	project := fs.String("project", "", "only the open decisions of this project")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 || !*all {
		return cli.Usagef("decision confirm takes one decision, or --all [--project P]: %s", decisionUsage)
	}
	c, err := daemonClient(g, "decision confirm")
	if err != nil {
		return err
	}
	open, err := c.Decisions(ctx, true)
	if err != nil {
		return fmt.Errorf("decision confirm --all: %w", err)
	}
	var ids []string
	for _, d := range open.Decisions {
		if *project == "" || d.Project == *project {
			ids = append(ids, d.ID)
		}
	}
	if len(ids) == 0 {
		out.Println(decisionNoneOpen)
		return nil
	}
	res, err := c.ConfirmDecisions(ctx, ids)
	if err != nil {
		return fmt.Errorf("decision confirm --all: %w", err)
	}
	for _, r := range res.Results {
		line := r.ID + ": " + r.Status
		if r.Detail != "" {
			line += ": " + r.Detail
		}
		out.Println(line)
	}
	out.Println(fmt.Sprintf("%d confirmed, %d already resolved, %d unknown, %d failed", res.Confirmed, res.Resolved, res.NotFound, res.Failed))
	if res.Failed > 0 {
		return fmt.Errorf("decision confirm --all: %d of %d decisions failed; run it again to confirm the rest", res.Failed, len(ids))
	}
	return nil
}
