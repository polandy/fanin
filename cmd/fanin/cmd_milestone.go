package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/milestone"
	"github.com/polandy/fanin/internal/model"
)

// The milestone actions.
const (
	// taskMilestone moves a task into or out of a milestone and sets its size (SCENARIOS MS-4, MS-12).
	taskMilestone = "milestone"
	msAdd         = "add"
	msList        = "list"
	msShow        = "show"
	msPropose     = "propose"
	msClose       = "close"
)

func init() {
	register(Command{
		Name: "milestone",
		Summary: "plan and run a project's increments: milestone add|list|show|propose|close " +
			"(--project, --title, --goal, --reason)",
		Run: runMilestone,
	})
}

func runMilestone(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 {
		return cli.Usagef("milestone needs an action: fanin milestone %s|%s|%s|%s|%s", msAdd, msList, msShow, msPropose,
			msClose)
	}
	switch args[0] {
	case msAdd:
		return runMilestoneAdd(ctx, g, out, args[1:])
	case msList:
		return runMilestoneList(ctx, g, out, args[1:])
	case msShow:
		return runMilestoneShow(ctx, g, out, args[1:])
	case msPropose:
		return runMilestoneOne(ctx, g, out, args[1:], msPropose)
	case msClose:
		return runMilestoneOne(ctx, g, out, args[1:], msClose)
	}
	return cli.Usagef("unknown milestone action %q; use %s, %s, %s, %s or %s", args[0], msAdd, msList, msShow,
		msPropose, msClose)
}

func milestoneFlags(action string) *flag.FlagSet {
	fs := flag.NewFlagSet("milestone "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// runMilestoneAdd runs fanin milestone add --project P --title T --goal G (SCENARIOS MS-1).
func runMilestoneAdd(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := milestoneFlags(msAdd)
	project := fs.String("project", "", "project name")
	title := fs.String("title", "", "short name of the increment")
	goal := fs.String("goal", "", "one paragraph: what the increment delivers")
	if err := parseTaskFlags(fs, args); err != nil {
		return err
	}
	if *project == "" || strings.TrimSpace(*title) == "" || strings.TrimSpace(*goal) == "" || fs.NArg() != 0 {
		return cli.Usagef("milestone add needs --project, --title and --goal: fanin milestone add --project P " +
			"--title TEXT --goal TEXT")
	}
	c, err := daemonClient(g, "milestone add")
	if err != nil {
		return err
	}
	m, err := c.AddMilestone(ctx, wire.MilestoneRequest{Project: *project, Title: *title, Goal: *goal})
	if err != nil {
		return taskError("milestone add", err)
	}
	out.Println(m.ID)
	return nil
}

// runMilestoneList runs fanin milestone list [--project P]: one line per milestone with its progress (MS-12).
func runMilestoneList(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := milestoneFlags(msList)
	project := fs.String("project", "", "project name; empty lists every project")
	if err := parseTaskFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("milestone list takes no arguments besides --project")
	}
	c, err := daemonClient(g, "milestone list")
	if err != nil {
		return err
	}
	ms, err := c.Milestones(ctx, *project)
	if err != nil {
		return fmt.Errorf("milestone list: %w", err)
	}
	for _, m := range ms.Milestones {
		out.Println(fmt.Sprintf("%s\t%s\t%s\t%s\t%s", m.ID, m.Project, m.State, MilestoneProgress(m), m.Title))
	}
	return nil
}

// MilestoneProgress is a milestone's progress for one line: done of total, dropped and the forecast.
func MilestoneProgress(m wire.Milestone) string {
	line := fmt.Sprintf("%d/%d done", m.Done, m.Total)
	if m.Dropped > 0 {
		line += fmt.Sprintf(", %d dropped", m.Dropped)
	}
	if m.State == string(model.MilestoneActive) || m.State == string(model.MilestonePlanned) {
		line += ", " + milestone.ForecastText(m.ForecastDays)
	}
	return line
}

// runMilestoneShow runs fanin milestone show <id>: the milestone, its report, retro and tasks.
func runMilestoneShow(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("milestone show needs exactly one milestone: fanin milestone show <id>")
	}
	c, err := daemonClient(g, "milestone show")
	if err != nil {
		return err
	}
	d, err := c.Milestone(ctx, args[0])
	if err != nil {
		return fmt.Errorf("milestone show %s: %w", args[0], err)
	}
	m := d.Milestone
	out.Println(fmt.Sprintf("%s\t%s\t%s\t%s", m.ID, m.State, MilestoneProgress(m), m.Title))
	out.Println("goal: " + m.Goal)
	if m.Report != "" {
		out.Println(fmt.Sprintf("report (failed rounds %d): %s", m.Rounds, m.Report))
	}
	if m.Retro != "" {
		out.Println(m.Retro)
	}
	for _, t := range d.Tasks {
		out.Println(fmt.Sprintf("  %s\t%s\t%s\t%s", t.ID, t.State, sizeOrDefault(t.Size), t.Title))
	}
	return nil
}

func sizeOrDefault(s string) string {
	if s == "" {
		return string(model.SizeM) + "?"
	}
	return s
}

// runMilestoneOne runs propose or close on one milestone (SCENARIOS MS-3, MS-13).
func runMilestoneOne(ctx context.Context, g Globals, out cli.Output, args []string, action string) error {
	usage := fmt.Sprintf("milestone %s needs exactly one milestone: fanin milestone %s <id>", action, action)
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := milestoneFlags(action)
	reason := fs.String("reason", "", "why the milestone closes")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || (action == msPropose && *reason != "") {
		return cli.Usagef("%s", usage)
	}
	c, err := daemonClient(g, "milestone "+action)
	if err != nil {
		return err
	}
	var ack wire.Ack
	if action == msPropose {
		ack, err = c.ProposeMilestone(ctx, id)
	} else {
		ack, err = c.CloseMilestone(ctx, id, *reason)
	}
	if err != nil {
		return fmt.Errorf("milestone %s %s: %w", action, id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

// runTaskMilestone runs fanin task milestone <task> --milestone M | --none [--size S|M|L] (SCENARIOS MS-4, MS-12).
func runTaskMilestone(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task milestone needs one task and --milestone, --none or --size: fanin task milestone <task> " +
		"[--milestone M | --none] [--size S|M|L]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := milestoneFlags(taskMilestone)
	ms := fs.String("milestone", "", "milestone the task moves into")
	none := fs.Bool("none", false, "move the task out of its milestone")
	size := fs.String("size", "", "size class S, M or L")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*ms != "" && *none) || (*ms == "" && !*none && *size == "") {
		return cli.Usagef("%s", usage)
	}
	req := wire.TaskMilestoneRequest{Size: *size}
	if *ms != "" || *none {
		req.Milestone = ms
	}
	c, err := daemonClient(g, "task milestone")
	if err != nil {
		return err
	}
	ack, err := c.MoveTask(ctx, id, req)
	if err != nil {
		return fmt.Errorf("task milestone %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

// renderMilestones renders the planned and open milestones of project, one indented line each (SCENARIOS MS-14).
func renderMilestones(ms []wire.Milestone, project string) string {
	var sb strings.Builder
	for _, m := range ms {
		if m.Project == project {
			fmt.Fprintf(&sb, "%smilestone %s %s, %s: %s\n", overviewIndent, m.ID, m.State, MilestoneProgress(m), m.Title)
		}
	}
	return sb.String()
}
