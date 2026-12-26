package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/cli"
)

// noteFlagHelp describes --note of answer and task resume.
const noteFlagHelp = "note for the task's next run, put into its prompt once; " +
	"without it a run that reported blocked is told to take its own recommendation"

// resumeFlags are the flags of task resume, with the values of --reason and --note.
func resumeFlags() (fs *flag.FlagSet, reason, note *string) {
	fs = flag.NewFlagSet("task resume", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs, fs.String("reason", "", "why the task runs again"), fs.String("note", "", noteFlagHelp)
}

// runTaskResume runs task resume with an optional --reason and --note, the owner's text for the next run (SCENARIOS OA-11, OA-100).
func runTaskResume(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task resume needs exactly one task: fanin task resume <task> [--reason TEXT] [--note TEXT]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs, reason, note := resumeFlags()
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	var hand *string
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "note" {
			hand = note
		}
	})
	if hand != nil && strings.TrimSpace(*hand) == "" {
		return cli.Usagef("--note is empty; give the text for the next run or leave --note out")
	}
	c, err := daemonClient(g, "task resume")
	if err != nil {
		return err
	}
	ack, err := c.ResumeTaskNote(ctx, id, *reason, hand)
	if err != nil {
		return fmt.Errorf("task resume %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}
