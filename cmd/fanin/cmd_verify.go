package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/render"
)

const (
	verifyCmd    = "verify"
	verifyInit   = "init"
	verifyStatus = "status"
	verifyShow   = "show"
)

const verifyUsage = "verify needs an action: fanin verify init <project> [--app NAME] | status [project] [--json] | show <task> [--json]"

// verifyClock dates the ages of verify status and show; tests replace it.
var verifyClock clock.Clock = clock.Real{}

func init() {
	register(Command{
		Name:    verifyCmd,
		Summary: "verify init <project> [--app NAME] queues the skill setup; verify status [project] and verify show <task> print the verify results [--json]",
		Run:     runVerify,
	})
}

// runVerify runs fanin verify init PROJECT [--app NAME] (SCENARIOS VF-21, VF-23).
func runVerify(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case verifyStatus:
			return runVerifyStatus(ctx, g, out, args[1:])
		case verifyShow:
			return runVerifyShow(ctx, g, out, args[1:])
		}
	}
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

// runVerifyStatus runs fanin verify status [PROJECT] [--json] (SCENARIOS VF-54).
func runVerifyStatus(ctx context.Context, g Globals, out cli.Output, args []string) error {
	pos, asJSON, err := verifyArgs("verify status", args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return cli.Usagef("verify status takes at most one project: %s", verifyUsage)
	}
	c, err := daemonClient(g, "verify status")
	if err != nil {
		return err
	}
	projects := pos
	if len(projects) == 0 {
		snap, err := c.Snapshot(ctx)
		if err != nil {
			return fmt.Errorf("verify status: read the project list from %s: %w", g.DaemonURL, err)
		}
		projects = snap.Projects
	}
	var views []verifyStatusView
	for _, p := range projects {
		v, err := readVerifyStatus(ctx, c, p)
		if err != nil {
			return err
		}
		views = append(views, v)
	}
	if asJSON {
		if len(pos) == 1 {
			return printJSON(out, views[0])
		}
		return printJSON(out, views)
	}
	for _, v := range views {
		out.Printf("%s", render.VerifyStatus(v.VerifyProject, v.History, verifyClock.Now()))
	}
	return nil
}

// verifyStatusView is the project's feature map with the history of each feature that has a driven result.
type verifyStatusView struct {
	wire.VerifyProject
	History map[string]wire.VerifyHistory `json:"history,omitempty"`
}

func readVerifyStatus(ctx context.Context, c *client.Client, project string) (verifyStatusView, error) {
	p, err := c.VerifyProject(ctx, project)
	if err != nil {
		return verifyStatusView{}, fmt.Errorf("verify status %s: %w", project, err)
	}
	v := verifyStatusView{VerifyProject: p, History: map[string]wire.VerifyHistory{}}
	for _, f := range p.Features {
		if f.Last == nil {
			continue
		}
		h, err := c.VerifyHistory(ctx, project, f.Name, render.VerifyStripLen)
		if err != nil {
			return verifyStatusView{}, fmt.Errorf("verify status %s: history of %s: %w", project, f.Name, err)
		}
		v.History[f.Name] = h
	}
	return v, nil
}

// runVerifyShow runs fanin verify show TASK [--json] (SCENARIOS VF-55).
func runVerifyShow(ctx context.Context, g Globals, out cli.Output, args []string) error {
	pos, asJSON, err := verifyArgs("verify show", args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return cli.Usagef("verify show takes one task: %s", verifyUsage)
	}
	c, err := daemonClient(g, "verify show")
	if err != nil {
		return err
	}
	t, err := c.VerifyTask(ctx, pos[0])
	if err != nil {
		return fmt.Errorf("verify show %s: %w", pos[0], err)
	}
	if asJSON {
		return printJSON(out, t)
	}
	out.Printf("%s", render.VerifyShow(t, verifyClock.Now()))
	return nil
}

// verifyArgs splits args into positionals and --json; flags may come before or after the positionals.
func verifyArgs(name string, args []string) ([]string, bool, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "print the API's wire types as JSON")
	var pos []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			return nil, false, cli.Usagef("%s: %v", name, err)
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if slices.ContainsFunc(pos, func(a string) bool { return strings.HasPrefix(a, "-") }) {
		return nil, false, cli.Usagef("%s: unexpected argument in %v", name, pos)
	}
	return pos, *asJSON, nil
}

func printJSON(out cli.Output, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the answer as JSON: %w", err)
	}
	out.Println(string(raw))
	return nil
}
