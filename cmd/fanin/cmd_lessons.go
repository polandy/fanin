package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
)

// The lessons command and its actions.
const (
	lessonsCmd   = "lessons"
	lessonsList  = "list"
	lessonsRm    = "rm"
	lessonsUsage = "lessons needs an action: fanin lessons list [--project P] | fanin lessons rm <project> <id>"
	lessonsEmpty = "no lessons memory"
)

func init() {
	register(Command{
		Name:    lessonsCmd,
		Summary: "list the lessons memory workers wrote after fix rounds, or remove one entry: lessons list [--project P] | lessons rm <project> <id>",
		Run:     runLessons,
	})
}

func runLessons(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 {
		return runLessonsList(ctx, g, out, lessonsCmd, nil)
	}
	switch args[0] {
	case lessonsList:
		return runLessonsList(ctx, g, out, lessonsCmd+" "+lessonsList, args[1:])
	case lessonsRm:
		if len(args) != 3 {
			return cli.Usagef("lessons rm needs a project and an id: %s", lessonsUsage)
		}
		id, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil || id <= 0 {
			return cli.Usagef("lessons rm: id %q is no entry number; take it from fanin lessons list", args[2])
		}
		c, err := daemonClient(g, lessonsCmd+" "+lessonsRm)
		if err != nil {
			return err
		}
		if err := c.DeleteLesson(ctx, args[1], id); err != nil {
			return fmt.Errorf("lessons rm %s %d: %w", args[1], id, err)
		}
		out.Println(fmt.Sprintf("removed lesson %d of %s", id, args[1]))
		return nil
	}
	return cli.Usagef("%s", lessonsUsage)
}

// runLessonsList prints the lessons memory; fanin lessons list and fanin stats lessons share it (SCENARIOS RC-14).
func runLessonsList(ctx context.Context, g Globals, out cli.Output, name string, args []string) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "only this project's memory")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s takes no argument: %s", name, lessonsUsage)
	}
	c, err := daemonClient(g, name)
	if err != nil {
		return err
	}
	l, err := c.StatsLessons(ctx, *project)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	out.Printf("%s", renderLessons(l))
	return nil
}

// renderLessons prints each project's memory: a header with its size and outcome counts, then every entry with
// its fields and provenance.
func renderLessons(l wire.StatsLessons) string {
	if len(l.Projects) == 0 {
		return lessonsEmpty + "\n"
	}
	var b strings.Builder
	for _, p := range l.Projects {
		counts := make([]string, 0, len(model.LearnOutcomes))
		for _, o := range model.LearnOutcomes {
			counts = append(counts, fmt.Sprintf("%s %d", o, p.Counts[string(o)]))
		}
		fmt.Fprintf(&b, "%s: %d entries, %d chars; %s\n", p.Project, len(p.Entries), p.Chars, strings.Join(counts, ", "))
		for _, e := range p.Entries {
			fmt.Fprintf(&b, "  %d [%s] %s (%d hits; PR #%d, task %s, merged %s)\n", e.ID, e.Cause, e.Rule, e.Hits, e.PR,
				e.TaskID, e.MergedAt.Format(time.DateOnly))
			for _, f := range []struct{ key, value string }{{learn.KeyWhy, e.Why}, {learn.KeyTrigger, e.Trigger},
				{learn.KeyBad, e.Bad}, {learn.KeyGood, e.Good}, {learn.KeyCheck, e.Check}} {
				if f.value != "" {
					fmt.Fprintf(&b, "      %s: %s\n", f.key, strings.ReplaceAll(f.value, "\n", "\n        "))
				}
			}
		}
	}
	return b.String()
}
