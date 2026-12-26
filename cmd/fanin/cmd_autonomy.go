package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

const autonomyUsage = "fanin autonomy [show] [--project P] | set [--project P] [--policy autopilot|ask] " +
	"[--answers-per-task N] [--resumes-per-task N] [--new-tasks-per-run N] [--merges-per-run N] | clear --project P"

const (
	autonomyShow  = "show"
	autonomySet   = "set"
	autonomyClear = "clear"
	// autonomyGlobal names the global scope in the output.
	autonomyGlobal = "global"
)

func init() {
	register(Command{
		Name:    "autonomy",
		Summary: "what fanin does by itself: autonomy [show|set|clear] [--project P]",
		Run:     runAutonomy,
	})
}

// runAutonomy runs fanin autonomy: show (the default), set and clear (SCENARIOS AU-23).
func runAutonomy(ctx context.Context, g Globals, out cli.Output, args []string) error {
	verb := autonomyShow
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		verb, args = args[0], args[1:]
	}
	a, err := parseAutonomy(verb, args)
	if err != nil {
		return err
	}
	c, err := daemonClient(g, "autonomy")
	if err != nil {
		return err
	}
	switch verb {
	case autonomySet:
		return autonomyAck(out, a.project, func() (wire.Ack, error) { return c.SetAutonomy(ctx, a.project, a.change) })
	case autonomyClear:
		return autonomyAck(out, a.project, func() (wire.Ack, error) { return c.ClearProjectAutonomy(ctx, a.project) })
	}
	return showAutonomy(ctx, c, out, a.project)
}

// autonomyArgs are the flags of one autonomy call.
type autonomyArgs struct {
	project string
	change  wire.AutonomyRequest
}

// parseAutonomy checks the flags of verb; a bad one is a usage error before any request.
func parseAutonomy(verb string, args []string) (autonomyArgs, error) {
	fs := flag.NewFlagSet("autonomy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "one project instead of the global value")
	policy := fs.String("policy", "", "autopilot or ask")
	limits := map[string]*int{}
	for _, name := range []string{"answers-per-task", "resumes-per-task", "new-tasks-per-run", "merges-per-run"} {
		limits[name] = fs.Int(name, 0, "at least 1")
	}
	if err := fs.Parse(args); err != nil {
		return autonomyArgs{}, cli.Usagef("%v; %s", err, autonomyUsage)
	}
	if fs.NArg() != 0 {
		return autonomyArgs{}, cli.Usagef("%s", autonomyUsage)
	}
	named := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { named[f.Name] = true })
	delete(named, "project")
	switch {
	case verb != autonomyShow && verb != autonomySet && verb != autonomyClear,
		verb != autonomySet && len(named) > 0, verb == autonomySet && len(named) == 0:
		return autonomyArgs{}, cli.Usagef("%s", autonomyUsage)
	case verb == autonomyClear && *project == "":
		return autonomyArgs{}, cli.Usagef("autonomy clear needs --project: the global value is never cleared; %s",
			autonomyUsage)
	}
	a := autonomyArgs{project: *project}
	for name := range named {
		if name == "policy" {
			a.change.Policy = policy
			continue
		}
		if a.change.Limits == nil {
			a.change.Limits = &wire.AutonomyLimitsChange{}
		}
		setLimit(a.change.Limits, name, limits[name])
	}
	return a, nil
}

func setLimit(l *wire.AutonomyLimitsChange, name string, value *int) {
	switch name {
	case "answers-per-task":
		l.AnswersPerTask = value
	case "resumes-per-task":
		l.ResumesPerTask = value
	case "new-tasks-per-run":
		l.NewTasksPerRun = value
	case "merges-per-run":
		l.MergesPerRun = value
	}
}

func autonomyAck(out cli.Output, project string, call func() (wire.Ack, error)) error {
	scope := project
	if scope == "" {
		scope = autonomyGlobal
	}
	ack, err := call()
	if err != nil {
		return fmt.Errorf("autonomy of %s: %w", scope, err)
	}
	out.Println(scope + ": " + ack.Detail)
	return nil
}

func showAutonomy(ctx context.Context, c *client.Client, out cli.Output, project string) error {
	s, err := c.Settings(ctx)
	if err != nil {
		return fmt.Errorf("autonomy: %w", err)
	}
	if project == "" {
		out.Println(autonomyLine(autonomyGlobal, s.Global.Policy, s.Global.Limits))
	}
	found := project == ""
	for _, p := range s.Projects {
		if project != "" && p.Project != project {
			continue
		}
		found = true
		from := "follows global"
		if p.Own {
			from = "own"
		}
		out.Println(autonomyLine(p.Project, p.Policy, p.Limits) + " (" + from + ")")
	}
	if !found {
		return fmt.Errorf("autonomy: unknown project %q; fanin autonomy lists the configured ones", project)
	}
	return nil
}

func autonomyLine(scope, policy string, l wire.AutonomyLimits) string {
	return fmt.Sprintf("%s: policy=%s answers_per_task=%d resumes_per_task=%d new_tasks_per_run=%d merges_per_run=%d",
		scope, policy, l.AnswersPerTask, l.ResumesPerTask, l.NewTasksPerRun, l.MergesPerRun)
}
