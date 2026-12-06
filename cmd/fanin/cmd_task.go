package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

// The task actions.
const (
	taskAdd      = "add"
	taskList     = "list"
	taskImport   = "import"
	taskCancel   = "cancel"
	taskResume   = "resume"
	taskRelease  = "release"
	taskPriority = "priority"
	taskExpedite = "expedite"
	taskPromote  = "promote"
	taskDrop     = "drop"
	// taskScope widens a live task's allowed_paths (SCENARIOS SC-3).
	taskScope = "scope"
	// taskSupersede points a failed or canceled task at its replacement (SCENARIOS OA-48).
	taskSupersede = "supersede"
)

func init() {
	register(Command{
		Name: "task",
		Summary: "queue, list, cancel, supersede, resume, release and prioritize tasks: " +
			"task add|list|import|cancel|supersede|resume|release|priority|expedite|promote|drop|scope|milestone (--project, --task, --analyze or --plan, --reason)",
		Run: runTask,
	})
}

func runTask(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 {
		return cli.Usagef("task needs an action: fanin task %s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s", taskAdd, taskList,
			taskImport, taskCancel, taskSupersede, taskResume, taskRelease, taskPriority, taskExpedite, taskPromote,
			taskDrop, taskScope, taskMilestone)
	}
	switch args[0] {
	case taskAdd:
		return runTaskAdd(ctx, g, out, args[1:])
	case taskList:
		return runTaskList(ctx, g, out, args[1:])
	case taskImport:
		return runTaskImport(ctx, g, out, args[1:])
	case taskCancel:
		return runTaskCancel(ctx, g, out, args[1:])
	case taskSupersede:
		return runTaskSupersede(ctx, g, out, args[1:])
	case taskResume:
		return runTaskReason(ctx, g, out, args[1:], taskResume, "why the task runs again",
			(*client.Client).ResumeTask)
	case taskRelease:
		return runTaskRelease(ctx, g, out, args[1:])
	case taskPriority:
		return runTaskPriority(ctx, g, out, args[1:])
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
	}
	return cli.Usagef("unknown task action %q; use %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s or %s", args[0],
		taskAdd, taskList, taskImport, taskCancel, taskSupersede, taskResume, taskRelease, taskPriority, taskExpedite,
		taskPromote, taskDrop, taskScope, taskMilestone)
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

// runTaskExpedite runs fanin task expedite <task> [--reason TEXT] [--force]; --force enters the fix lane although an
// open lane task fixes the same cause (SCENARIOS OA-32, CH-38).
func runTaskExpedite(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task expedite needs exactly one task: fanin task expedite <task> [--reason TEXT] [--force]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task expedite", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reason := fs.String("reason", "", "why the task starts now")
	force := fs.Bool("force", false, "enter the fix lane although an open lane task fixes the same cause")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	c, err := daemonClient(g, "task expedite")
	if err != nil {
		return err
	}
	ack, err := c.ExpediteTask(ctx, id, *reason, *force)
	if err != nil {
		return fmt.Errorf("task expedite %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

// runTaskCancel runs fanin task cancel <task> [--replacement ID] [--reason TEXT] (SCENARIOS OA-8, OA-22).
func runTaskCancel(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task cancel needs exactly one task: fanin task cancel <task> [--replacement ID] [--reason TEXT]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task cancel", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repl := fs.String("replacement", "", "task that takes over the waits on the canceled one")
	reason := fs.String("reason", "", "why the task ends")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	c, err := daemonClient(g, "task cancel")
	if err != nil {
		return err
	}
	ack, err := c.Cancel(ctx, id, *repl, *reason)
	if err != nil {
		return fmt.Errorf("task cancel %s: %w", id, err)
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

// runTaskPriority sets the priority of a queued task (SCENARIOS OA-20).
func runTaskPriority(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) != 2 {
		return cli.Usagef("task priority needs a task and a priority: fanin task priority <task> %s|%s",
			model.PriorityHigh, model.PriorityNormal)
	}
	id := args[0]
	p, err := model.ParsePriority(args[1])
	if err != nil {
		return cli.Usagef("task priority %s: %v; use %s or %s", id, err, model.PriorityHigh, model.PriorityNormal)
	}
	c, err := daemonClient(g, "task priority")
	if err != nil {
		return err
	}
	ack, err := c.SetPriority(ctx, id, string(p))
	if err != nil {
		return fmt.Errorf("task priority %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

func taskFlags(name string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet("task "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs, fs.String("project", "", "project name")
}

func parseTaskFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	return nil
}

// listFlag collects a repeatable flag.
type listFlag []string

func (a *listFlag) String() string     { return strings.Join(*a, ",") }
func (a *listFlag) Set(v string) error { *a = append(*a, v); return nil }

func runTaskAdd(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs, project := taskFlags(taskAdd)
	var after listFlag
	task := fs.String("task", "", "owner task text")
	analyze := fs.String("analyze", "", "owner question to analyse")
	planText := fs.String("plan", "", "goal or concrete plan to plan into tasks")
	mdl := fs.String("model", "", "worker model")
	worker := fs.String("worker", "", "worker kind")
	fs.Var(&after, "after", "task that must be done first (repeatable)")
	var allow listFlag
	fs.Var(&allow, "allow", "repo-relative path or glob the task may change (repeatable)")
	branch := fs.String("branch", "", "pushed branch the task continues instead of a new one")
	pr := fs.Int("pr", 0, "open PR of that branch; needs --branch, makes the task high priority by default")
	priority := fs.String("priority", "", "high or normal (default normal); a high task starts first")
	var labels listFlag
	fs.Var(&labels, "label", "task label for the project's model rules (repeatable)")
	upgrade := fs.Bool("upgrade", false, "ask for the project's upgrade model")
	fixFor := fs.String("fix-for", "", "task, PR number or hold the task fixes; it joins the fix lane and passes the PR limits")
	force := fs.Bool("force", false, "with --fix-for: enter the fix lane although an open lane task fixes the same cause")
	backlog := fs.Bool(string(model.TaskBacklog), false, "file the task as an idea in the backlog; fanin task promote queues it")
	replaces := fs.String("replaces", "", "failed or canceled task the new task supersedes")
	ms := fs.String("milestone", "", "milestone the task joins")
	size := fs.String("size", "", "size class S, M or L for the milestone forecast")
	if err := parseTaskFlags(fs, args); err != nil {
		return err
	}
	req := wire.TaskRequest{Backlog: *backlog, Labels: labels, Upgrade: *upgrade, Project: *project, Task: *task, Analyze: *analyze, Plan: *planText, Model: *mdl, Worker: *worker, After: after,
		AllowedPaths: allow, Branch: *branch, PR: *pr, Priority: *priority, FixFor: *fixFor, Force: *force, Replaces: *replaces,
		Milestone: *ms, Size: *size}
	if *project == "" || fs.NArg() != 0 {
		return cli.Usagef("task add needs --project and one of --task, --analyze or --plan: fanin task add --project P --task TEXT")
	}
	if err := (intake.TaskRequest{Task: *task, Analyze: *analyze, Plan: *planText, Worker: *worker, AllowedPaths: allow,
		Branch: *branch, PR: *pr, Priority: model.Priority(*priority), Backlog: *backlog, FixFor: *fixFor,
		Size: model.Size(*size)}).CheckFlags(); err != nil {
		return cli.Usagef("%v", err)
	}
	c, err := daemonClient(g, "task add")
	if err != nil {
		return err
	}
	t, err := c.AddTask(ctx, req)
	if err != nil {
		return taskError("task add", err)
	}
	out.Println(t.ID)
	if t.DuplicateOf != "" {
		out.Println(t.ID + ": " + model.FixMatch{Task: model.TaskID(t.DuplicateOf)}.DuplicateWaiting() +
			"; --force enters the lane anyway")
	}
	return nil
}

// taskError maps a refused request to a usage error; the daemon queued nothing.
func taskError(what string, err error) error {
	var ce *client.Error
	if errors.As(err, &ce) && ce.Status == http.StatusBadRequest {
		return cli.Usagef("%s: %s", what, ce.Message)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func runTaskList(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs, project := taskFlags(taskList)
	if err := parseTaskFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("task list takes no arguments besides --project")
	}
	c, err := daemonClient(g, "task list")
	if err != nil {
		return err
	}
	ts, err := c.Tasks(ctx, *project)
	if err != nil {
		return fmt.Errorf("task list: %w", err)
	}
	for _, t := range ts.Tasks {
		line := fmt.Sprintf("%s\t%s\t%s\t%s", t.ID, t.Project, t.State, t.Title)
		if len(t.After) > 0 {
			line += "\tafter " + strings.Join(t.After, ",")
		}
		if t.AfterError != "" {
			line += "\tafter unresolved: " + t.AfterError
		}
		if t.Priority == string(model.PriorityHigh) {
			line += "\tpriority " + t.Priority
		}
		if t.ModelRule != "" {
			line += fmt.Sprintf("\tmodel %s (%s)", t.Model, t.ModelRule)
		}
		if t.Milestone != "" {
			line += "\tmilestone " + t.Milestone
		}
		out.Println(line)
	}
	return nil
}

// importer adapts the API client to intake.Enqueuer; a task that exists maps back to intake.ErrExists.
type importer struct{ c *client.Client }

func (i importer) Enqueue(ctx context.Context, r intake.TaskRequest) (model.Task, error) {
	after := make([]string, 0, len(r.After))
	for _, id := range r.After {
		after = append(after, string(id))
	}
	_, err := i.c.AddTask(ctx, wire.TaskRequest{ID: string(r.ID), Project: r.Project, Task: r.Task, Model: r.Model,
		After: after, Replaces: r.Replaces})
	var ce *client.Error
	if errors.As(err, &ce) && ce.Status == http.StatusConflict {
		return model.Task{}, fmt.Errorf("%w: %s", intake.ErrExists, ce.Message)
	}
	return model.Task{}, err
}

func runTaskImport(ctx context.Context, g Globals, out cli.Output, args []string) error {
	// The file comes first: the flag package stops at the first non-flag.
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("task import needs a chain file first: fanin task import <file> --project P")
	}
	file := args[0]
	fs, project := taskFlags(taskImport)
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if *project == "" || fs.NArg() != 0 {
		return cli.Usagef("task import needs --project: fanin task import <file> --project P")
	}
	f, err := os.Open(filepath.Clean(file))
	if err != nil {
		return fmt.Errorf("task import: %w; give the path of a chain file", err)
	}
	reqs, perr := intake.ChainRequests(*project, file, f)
	if cerr := f.Close(); perr == nil && cerr != nil {
		perr = fmt.Errorf("task import: close %s: %w", file, cerr)
	}
	if perr != nil {
		if errors.Is(perr, intake.ErrInvalid) {
			return cli.Usagef("%v", perr)
		}
		return perr
	}
	c, err := daemonClient(g, "task import")
	if err != nil {
		return err
	}
	added, skipped, err := intake.Import(ctx, importer{c}, reqs)
	if err != nil {
		return taskError("task import", err)
	}
	out.Printf("%s: %d added, %d skipped\n", file, added, skipped)
	return nil
}
