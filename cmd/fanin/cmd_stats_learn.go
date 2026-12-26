package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
)

const statsLearn = "learn"

// runStatsLearn prints one line per learn task: its cause, state, PR and the cause count before and after its merge.
func runStatsLearn(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("stats learn", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "only this project")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("stats learn takes no argument: %s", statsUsage)
	}
	c, err := daemonClient(g, statsCmd)
	if err != nil {
		return err
	}
	l, err := c.StatsLearn(ctx, *project)
	if err != nil {
		return fmt.Errorf("stats learn: %w", err)
	}
	if len(l.Tasks) == 0 {
		out.Println("no learn task yet")
		return nil
	}
	for _, t := range l.Tasks {
		pr := "no PR"
		if t.PR > 0 {
			pr = "PR #" + strconv.Itoa(t.PR)
		}
		window := learn.Span(time.Duration(t.WindowSeconds) * time.Second)
		after := "not merged"
		if t.After != nil {
			after = fmt.Sprintf("after %d since the merge (%s)", *t.After, t.MergeCommit)
		}
		verdict := ""
		if t.Verdict != "" {
			verdict = ", verdict " + t.Verdict
		}
		cause := t.Cause
		if t.Kind != "" && t.Kind != string(model.LearnFix) {
			cause += ", kind " + t.Kind
		}
		out.Printf("%s %s: cause %s, %s, %s; before %d in %s (threshold %d), %s%s\n", t.Project, t.Task, cause,
			t.State, pr, t.Before, window, t.Threshold, after, verdict)
	}
	return nil
}
