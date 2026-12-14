package main

import (
	"flag"
	"strings"

	"github.com/polandy/fanin/internal/cli"
)

// parseTaskFlags parses the flags of a task action; an error is a usage error.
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
