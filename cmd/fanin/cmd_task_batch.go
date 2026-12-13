package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// cmdTask is the name of the task command; taskBatch is its action that changes priorities and moves several tasks of
// one project's queue in one go (SCENARIOS OA-60).
const (
	cmdTask   = "task"
	taskBatch = "batch"
)

// The separators of a task batch op: <task>=<place>[:<ref>] or <task>=<priority>.
const (
	batchOpSep  = "="
	batchRefSep = ":"
	flagRev     = "revision"
)

// runTaskBatch applies priority changes and moves of one project's queue in one transaction and prints the command
// that undoes them (SCENARIOS OA-60).
func runTaskBatch(ctx context.Context, g Globals, out cli.Output, args []string) error {
	const usage = "task batch needs a project and ops: fanin task batch <project> [--revision N] " +
		"<task>=top|bottom|before:<task>|after:<task>|high|normal|low ..."
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	project := args[0]
	fs := flag.NewFlagSet(taskBatch, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rev := fs.Int64(flagRev, 0, "queue revision the batch was made for, as an undo prints it")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return cli.Usagef("task batch %s: no ops; %s", project, usage)
	}
	req := wire.QueueBatchRequest{Revision: *rev}
	for _, a := range fs.Args() {
		op, err := parseBatchOp(a)
		if err != nil {
			return cli.Usagef("task batch %s: %v; %s", project, err, usage)
		}
		req.Ops = append(req.Ops, op)
	}
	c, err := daemonClient(g, "task batch")
	if err != nil {
		return err
	}
	res, err := c.QueueBatch(ctx, project, req)
	if err != nil {
		return fmt.Errorf("task batch %s: %w", project, err)
	}
	out.Println(fmt.Sprintf("%s: %d ops applied, queue revision %d", project, len(req.Ops), res.Revision))
	if len(res.Undo.Ops) > 0 {
		out.Println("undo: " + batchCommand(project, res.Undo))
	}
	return nil
}

// parseBatchOp reads one <task>=<spec> op.
func parseBatchOp(a string) (wire.QueueOp, error) {
	id, spec, ok := strings.Cut(a, batchOpSep)
	if !ok || id == "" || spec == "" {
		return wire.QueueOp{}, fmt.Errorf("op %q is not <task>=<place or priority>", a)
	}
	if _, err := model.ParsePriority(spec); err == nil {
		return wire.QueueOp{Task: id, Priority: spec}, nil
	}
	place, ref, _ := strings.Cut(spec, batchRefSep)
	p, err := model.ParsePlacement(place)
	if err != nil {
		return wire.QueueOp{}, fmt.Errorf("op %q: %q is no placement or priority", a, spec)
	}
	if p.NeedsRef() == (ref == "") {
		return wire.QueueOp{}, fmt.Errorf("op %q: before and after name a task (%s:<task>), top and bottom none", a, place)
	}
	return wire.QueueOp{Task: id, Place: place, Ref: ref}, nil
}

// batchCommand is the fanin command line that sends b.
func batchCommand(project string, b wire.QueueBatchRequest) string {
	parts := []string{"fanin", cmdTask, taskBatch, project, "--" + flagRev, strconv.FormatInt(b.Revision, 10)}
	for _, op := range b.Ops {
		if op.Priority != "" {
			parts = append(parts, op.Task+batchOpSep+op.Priority)
		}
		if op.Place != "" {
			parts = append(parts, op.Task+batchOpSep+strings.Join(slices.DeleteFunc([]string{op.Place, op.Ref},
				func(s string) bool { return s == "" }), batchRefSep))
		}
	}
	return strings.Join(parts, " ")
}
