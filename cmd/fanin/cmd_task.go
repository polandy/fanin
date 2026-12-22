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
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The task actions.
const (
	taskAdd  = "add"
	taskList = "list"
	// taskEvents pages through the events of one task, oldest first (SCENARIOS AC-17).
	taskEvents   = "events"
	taskImport   = "import"
	taskCancel   = "cancel"
	taskResume   = "resume"
	taskRelease  = "release"
	taskPriority = "priority"
	// taskLane re-tags a queued task into a lane of its serial_parallel lanes project (SCENARIOS CH-66).
	taskLane     = "lane"
	taskExpedite = "expedite"
	// taskMove puts a queued task elsewhere in its project's queue (SCENARIOS OA-55).
	taskMove    = "move"
	taskPromote = "promote"
	taskDrop    = "drop"
	// taskScope widens a live task's allowed_paths (SCENARIOS SC-3).
	taskScope = "scope"
	// taskSupersede points a failed or canceled task at its replacement (SCENARIOS OA-48).
	taskSupersede = "supersede"
	// taskRepair runs the repair an undriven task names (SCENARIOS WD-31).
	taskRepair = "repair"
)

func init() {
	register(Command{
		Name: cmdTask,
		Summary: "queue, list, cancel, supersede, resume, release and prioritize tasks: " +
			"task add|list|events|import|edit|cancel|supersede|resume|release|priority|lane|move|batch|expedite|promote|drop|scope|milestone|repair (--project, --task, --analyze or --plan, --reason, --state, --limit)",
		Run: runTask,
	})
}

func runTask(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 {
		return cli.Usagef("task needs an action: fanin task %s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s", taskAdd, taskList,
			taskEvents, taskImport, taskEdit, taskCancel, taskSupersede, taskResume, taskRelease, taskPriority, taskLane, taskMove, taskBatch, taskExpedite, taskPromote,
			taskDrop, taskScope, taskMilestone, taskRepair)
	}
	switch args[0] {
	case taskAdd:
		return runTaskAdd(ctx, g, out, args[1:])
	case taskList:
		return runTaskList(ctx, g, out, args[1:])
	case taskEvents:
		return runTaskEvents(ctx, g, out, args[1:])
	case taskImport:
		return runTaskImport(ctx, g, out, args[1:])
	case taskEdit:
		return runTaskEdit(ctx, g, out, args[1:])
	case taskCancel:
		return runTaskCancel(ctx, g, out, args[1:])
	case taskSupersede:
		return runTaskSupersede(ctx, g, out, args[1:])
	case taskResume:
		return runTaskResume(ctx, g, out, args[1:])
	case taskRelease:
		return runTaskRelease(ctx, g, out, args[1:])
	case taskPriority:
		return runTaskPriority(ctx, g, out, args[1:])
	case taskLane:
		return runTaskLane(ctx, g, out, args[1:])
	case taskMove:
		return runTaskMove(ctx, g, out, args[1:])
	case taskBatch:
		return runTaskBatch(ctx, g, out, args[1:])
	case taskExpedite:
		return runTaskExpedite(ctx, g, out, args[1:])
	case taskPromote:
		return runTaskReason(ctx, g, out, args[1:], taskPromote, "why the idea becomes a task",
			(*client.Client).PromoteTask)
	case taskScope:
		return runTaskScope(ctx, g, out, args[1:])
	case taskMilestone:
		return runTaskMilestone(ctx, g, out, args[1:])
	case taskDrop:
		return runTaskReason(ctx, g, out, args[1:], taskDrop, "why the idea is dropped", (*client.Client).DropTask)
	case taskRepair:
		return runTaskRepair(ctx, g, out, args[1:])
	}
	return cli.Usagef("unknown task action %q; use %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s or %s", args[0],
		taskAdd, taskList, taskImport, taskEdit, taskCancel, taskSupersede, taskResume, taskRelease, taskPriority, taskLane, taskMove, taskBatch,
		taskExpedite, taskPromote, taskDrop, taskScope, taskMilestone, taskRepair)
}

// reasonCall is an owner command on one task that takes the owner's reason.
type reasonCall func(c *client.Client, ctx context.Context, task, reason string) (wire.Ack, error)

// runTaskReason runs the owner command action on one task with an optional --reason (SCENARIOS OA-11).
func runTaskReason(ctx context.Context, g Globals, out cli.Output, args []string, action, why string,
	call reasonCall) error {
	usage := fmt.Sprintf("task %s needs exactly one task: fanin task %s <task> [--reason TEXT]", action, action)
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reason := fs.String("reason", "", why)
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	c, err := daemonClient(g, "task "+action)
	if err != nil {
		return err
	}
	ack, err := call(c, ctx, id, *reason)
	if err != nil {
		return fmt.Errorf("task %s %s: %w", action, id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

// runTaskSupersede runs fanin task supersede <old> <new> [--reason TEXT] (SCENARIOS OA-48).
func runTaskSupersede(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task supersede needs the old and the new task: fanin task supersede <old> <new> [--reason TEXT]"
	if len(args) < 2 || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		return cli.Usagef("%s", usage)
	}
	old, by := args[0], args[1]
	fs := flag.NewFlagSet("task supersede", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reason := fs.String("reason", "", "why the new task replaces the old one")
	if err := parseTaskFlags(fs, args[2:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	c, err := daemonClient(g, "task supersede")
	if err != nil {
		return err
	}
	ack, err := c.Supersede(ctx, old, by, *reason)
	if err != nil {
		return fmt.Errorf("task supersede %s %s: %w", old, by, err)
	}
	out.Println(old + ": " + ack.Detail + " by " + by)
	return nil
}

// runTaskRelease runs fanin task release <task> [--drop-after ID] [--reason TEXT] (SCENARIOS OA-12).
func runTaskRelease(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task release needs exactly one task: fanin task release <task> [--drop-after ID] [--reason TEXT]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task release", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	drop := fs.String("drop-after", "", "the one failed or canceled after-task to drop; default all")
	reason := fs.String("reason", "", "why the dead waits are dropped")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	c, err := daemonClient(g, "task release")
	if err != nil {
		return err
	}
	ack, err := c.ReleaseTask(ctx, id, *drop, *reason)
	if err != nil {
		return fmt.Errorf("task release %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

func taskFlags(name string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet("task "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs, fs.String("project", "", "project name")
}

func runTaskList(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs, project := taskFlags(taskList)
	state := fs.String("state", "", "list the history of this ended state, newest first: done, failed or canceled")
	limit := fs.Int("limit", wire.ListPageSize, "tasks per page with --state")
	if err := parseTaskFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("task list takes no arguments besides --project, --state and --limit")
	}
	limitSet := false
	fs.Visit(func(f *flag.Flag) { limitSet = limitSet || f.Name == "limit" })
	if *state == "" && limitSet {
		return cli.Usagef("task list: --limit pages the history; add --state done, failed or canceled")
	}
	if *state != "" && !store.Ended(model.TaskState(*state)) {
		return cli.Usagef("task list: --state %q is no ended state; pass done, failed or canceled", *state)
	}
	if *limit < 1 {
		return cli.Usagef("task list: --limit %d is no page size; pass 1 to %d", *limit, wire.ListPageMax)
	}
	c, err := daemonClient(g, "task list")
	if err != nil {
		return err
	}
	if *state == "" {
		ts, err := c.Tasks(ctx, *project)
		if err != nil {
			return fmt.Errorf("task list: %w", err)
		}
		printTasks(out, ts.Tasks)
		return nil
	}
	return printTaskHistory(ctx, c, out, client.TaskHistoryQuery{State: *state, Project: *project, Limit: *limit})
}
