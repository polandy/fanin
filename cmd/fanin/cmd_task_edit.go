package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

// taskEdit changes a queued task that never started (SCENARIOS IN-7).
const taskEdit = "edit"

// editUsage is the usage line of fanin task edit.
const editUsage = "task edit needs one task and a field to change: fanin task edit <task> [--task TEXT|--task-file PATH] " +
	"[--title TEXT] [--model M] [--priority high|normal|low] [--after ID ...]"

// runTaskEdit runs fanin task edit: it sends only the flags given, so an absent one keeps its value; --after "" drops
// every wait (SCENARIOS IN-7, IN-10).
func runTaskEdit(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", editUsage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task "+taskEdit, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	text := fs.String("task", "", "the new task text")
	file := fs.String("task-file", "", "file that holds the new task text")
	title := fs.String("title", "", "the new title")
	mdl := fs.String("model", "", "the new worker model")
	priority := fs.String("priority", "", "high, normal or low")
	var after listFlag
	fs.Var(&after, "after", `task that must be done first, or only started with ID@started (repeatable); --after "" drops every wait`)
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", editUsage)
	}
	req, err := editBody(fs, *text, *file, *title, *mdl, *priority, after)
	if err != nil {
		return err
	}
	c, err := daemonClient(g, "task "+taskEdit)
	if err != nil {
		return err
	}
	ed, err := c.EditTask(ctx, id, req)
	if err != nil {
		return fmt.Errorf("task edit %s: %w", id, err)
	}
	if len(ed.Fields) == 0 {
		out.Println(id + ": nothing changed")
	} else {
		out.Println(id + ": edited " + strings.Join(ed.Fields, ", "))
	}
	for _, w := range ed.Warnings {
		out.Println("warning: " + w)
	}
	return nil
}

// editBody is the PATCH body of the flags set on fs; --task and --task-file exclude each other.
func editBody(fs *flag.FlagSet, text, file, title, mdl, priority string, after []string) (wire.EditTaskRequest, error) {
	var req wire.EditTaskRequest
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["task"] && set["task-file"] {
		return req, cli.Usagef("task edit takes --task or --task-file, not both")
	}
	if set["task-file"] {
		b, err := os.ReadFile(file)
		if err != nil {
			return req, cli.Usagef("task edit: read --task-file %s: %v", file, err)
		}
		text, set["task"] = string(b), true
	}
	if set["task"] {
		req.Task = &text
	}
	if set["title"] {
		req.Title = &title
	}
	if set["model"] {
		req.Model = &mdl
	}
	if set["priority"] {
		req.Priority = &priority
	}
	if set["after"] {
		ids := make([]string, 0, len(after))
		for _, a := range after {
			if a != "" {
				ids = append(ids, a)
			}
		}
		req.After = &ids
	}
	if len(set) == 0 {
		return req, cli.Usagef("%s", editUsage)
	}
	return req, nil
}
