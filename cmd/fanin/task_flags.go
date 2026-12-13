package main

import (
	"flag"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/cli"
)

// taskFlags is the flag set of a task action with its --project flag.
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
