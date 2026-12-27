package main

import (
	"context"
	"errors"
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

func runTaskAdd(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs, project := taskFlags(taskAdd)
	var after listFlag
	task := fs.String("task", "", "owner task text")
	analyze := fs.String("analyze", "", "owner question to analyse")
	planText := fs.String("plan", "", "goal or concrete plan to plan into tasks")
	mdl := fs.String("model", "", "worker model")
	worker := fs.String("worker", "", "worker kind")
	fs.Var(&after, "after", "task ID this one waits for, of any project; add @started to wait only for its start, @verified for its check after the merge")
	var allow listFlag
	fs.Var(&allow, "allow", `repo-relative path or glob the task may change (repeatable); escape a literal bracket as \[id\]`)
	branch := fs.String("branch", "", "pushed branch the task continues instead of a new one")
	pr := fs.Int("pr", 0, "open PR of that branch; needs --branch, makes the task high priority by default")
	priority := fs.String("priority", "", "high, normal or low (default normal); a high task starts first, a low one last")
	var labels listFlag
	fs.Var(&labels, "label", "task label for the project's model rules (repeatable)")
	upgrade := fs.Bool("upgrade", false, "ask for the project's upgrade model")
	fixFor := fs.String("fix-for", "", "task, PR number or hold the task fixes; it joins the fix lane and passes the PR limits")
	foundBy := fs.String("found-by", "", "who found the defect: ci_main, gate_other, review_follow_up, acceptance, owner or production")
	force := fs.Bool("force", false, "with --fix-for: enter the fix lane although an open lane task fixes the same cause")
	backlog := fs.Bool(string(model.TaskBacklog), false, "file the task as an idea in the backlog; fanin task promote queues it")
	replaces := fs.String("replaces", "", "failed or canceled task the new task supersedes")
	ms := fs.String("milestone", "", "milestone the task joins")
	size := fs.String("size", "", "size class S, M or L for the milestone forecast")
	lane := fs.String("lane", "", "lane of a serial_parallel lanes project; default: derived from --allow")
	check := fs.Bool("check", false, "print the findings and the lane, queue nothing")
	accept := fs.Bool("accept-warnings", false, "queue the task despite its findings")
	if err := parseTaskFlags(fs, args); err != nil {
		return err
	}
	req := wire.TaskRequest{Backlog: *backlog, Labels: labels, Upgrade: *upgrade, Project: *project, Task: *task, Analyze: *analyze, Plan: *planText, Model: *mdl, Worker: *worker, After: after,
		AllowedPaths: allow, Branch: *branch, PR: *pr, Priority: *priority, FixFor: *fixFor, FoundBy: *foundBy, Force: *force, Replaces: *replaces,
		Milestone: *ms, Size: *size, Lane: *lane, AcceptWarnings: *accept}
	if *project == "" || fs.NArg() != 0 {
		return cli.Usagef("task add needs --project and one of --task, --analyze or --plan: fanin task add --project P --task TEXT")
	}
	if err := (intake.TaskRequest{Task: *task, Analyze: *analyze, Plan: *planText, Worker: *worker, AllowedPaths: allow,
		Branch: *branch, PR: *pr, Priority: model.Priority(*priority), Backlog: *backlog, FixFor: *fixFor,
		FoundBy: model.FoundBy(*foundBy), Size: model.Size(*size)}).CheckFlags(); err != nil {
		return cli.Usagef("%v", err)
	}
	c, err := daemonClient(g, "task add")
	if err != nil {
		return err
	}
	if *check {
		return checkTaskAdd(ctx, c, out, req)
	}
	t, err := c.AddTask(ctx, req)
	if err != nil {
		return taskError("task add", err)
	}
	out.Println(t.ID)
	printWarnings(out, t.ID, t.Warnings)
	if t.DuplicateOf != "" {
		out.Println(t.ID + ": " + model.FixMatch{Task: model.TaskID(t.DuplicateOf)}.DuplicateWaiting() +
			"; --force enters the lane anyway")
	}
	return nil
}

// checkTaskAdd prints the findings and lane of req and fails when the add would refuse it (SCENARIOS IN-27).
func checkTaskAdd(ctx context.Context, c *client.Client, out cli.Output, req wire.TaskRequest) error {
	got, err := dryRun(ctx, c, out, "check", req)
	if err != nil {
		return taskError("task add --check", err)
	}
	out.Println("lane: " + laneText(got.Lane))
	if err := got.Refusal(req.AcceptWarnings); err != nil {
		return cli.Usagef("task add --check: %v", err)
	}
	return nil
}

func laneText(lane string) string {
	if lane == "" {
		return "none (the project runs no lanes)"
	}
	return lane
}

// dryRun asks the daemon for the check of req and prints its findings and notices under label.
func dryRun(ctx context.Context, c *client.Client, out cli.Output, label string, req wire.TaskRequest) (intake.Checked, error) {
	got, err := c.CheckTask(ctx, req)
	if err != nil {
		return intake.Checked{}, err
	}
	printWarnings(out, label, got.Warnings)
	res := intake.Checked{Lane: got.Lane, Strict: got.Strict, Weak: got.WeakKind}
	for _, w := range got.Warnings {
		res.Warnings = append(res.Warnings, model.IntakeWarning{Code: w.Code, Message: w.Message})
	}
	return res, nil
}

// printWarnings prints each intake warning of task id (SCENARIOS IN-14).
func printWarnings(out cli.Output, id string, ws []wire.IntakeWarning) {
	for _, w := range ws {
		if intake.IsNotice(w.Code) {
			out.Errorf("%s: note: %s (%s)", id, w.Message, w.Code)
			continue
		}
		out.Errorf("%s: warning: %s (%s)", id, w.Message, w.Code)
	}
}

// taskError maps a refused request to a usage error; the daemon queued nothing.
func taskError(what string, err error) error {
	if ce := (*client.Error)(nil); errors.As(err, &ce) && ce.Status == http.StatusBadRequest {
		return cli.Usagef("%s: %s", what, ce.Message)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// importError maps a refused line to a usage error.
func importError(err error) error {
	if errors.Is(err, intake.ErrInvalid) {
		return cli.Usagef("task import: %v", err)
	}
	return fmt.Errorf("task import: %w", err)
}

// importer adapts the API client to intake.Linter; a task that exists maps back to intake.ErrExists.
type importer struct {
	c      *client.Client
	out    cli.Output
	accept bool
	// check prints the findings and lane of each line while it is linted.
	check bool
}

func wireTask(r intake.TaskRequest, accept bool) wire.TaskRequest {
	levels := model.Task{AfterVerified: r.AfterVerified, AfterStarted: r.AfterStarted}
	after := make([]string, len(r.After))
	for n, id := range r.After {
		after[n] = string(id) + model.AfterLevelSep + string(levels.LevelOf(id))
	}
	return wire.TaskRequest{ID: string(r.ID), Project: r.Project, Task: r.Task, Model: r.Model,
		After: after, Replaces: r.Replaces, AcceptWarnings: accept}
}

// asIntakeError maps the daemon's refusals back to intake's sentinels.
func asIntakeError(err error) error {
	ce := (*client.Error)(nil)
	switch {
	case !errors.As(err, &ce):
		return err
	case ce.Status == http.StatusConflict:
		return fmt.Errorf("%w: %s", intake.ErrExists, ce.Message)
	case ce.Status == http.StatusBadRequest:
		return fmt.Errorf("%w: %s", intake.ErrInvalid, ce.Message)
	}
	return err
}

func (i importer) Lint(ctx context.Context, r intake.TaskRequest) error {
	req := wireTask(r, i.accept)
	var got intake.Checked
	var err error
	if i.check {
		got, err = dryRun(ctx, i.c, i.out, string(r.ID), req)
	} else {
		got, err = dryRun(ctx, i.c, cli.Output{Out: io.Discard, Err: io.Discard}, string(r.ID), req)
	}
	if err != nil {
		return asIntakeError(err)
	}
	if i.check {
		i.out.Println(string(r.ID) + ": lane: " + laneText(got.Lane))
	}
	return got.Refusal(i.accept)
}

func (i importer) Enqueue(ctx context.Context, r intake.TaskRequest) (model.Task, error) {
	t, err := i.c.AddTask(ctx, wireTask(r, i.accept))
	printWarnings(i.out, string(r.ID), t.Warnings)
	return model.Task{}, asIntakeError(err)
}

func runTaskImport(ctx context.Context, g Globals, out cli.Output, args []string) error {
	// The file comes first: the flag package stops at the first non-flag.
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("task import needs a chain file first: fanin task import <file> --project P")
	}
	file := args[0]
	fs, project := taskFlags(taskImport)
	check := fs.Bool("check", false, "lint every line, print its findings and lane, queue nothing")
	accept := fs.Bool("accept-warnings", false, "queue lines despite their findings")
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
	imp := importer{c: c, out: out, accept: *accept, check: *check}
	if *check {
		pending, skipped, err := intake.Lint(ctx, imp, reqs)
		if err != nil {
			return importError(err)
		}
		out.Printf("%s: %d would be added, %d skipped\n", file, len(pending), skipped)
		return nil
	}
	added, skipped, err := intake.Import(ctx, imp, reqs)
	if err != nil {
		return importError(err)
	}
	out.Printf("%s: %d added, %d skipped\n", file, added, skipped)
	return nil
}
