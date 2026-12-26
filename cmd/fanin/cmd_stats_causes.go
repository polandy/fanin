package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

const (
	statsCauses      = "causes"
	causeReportRows  = 5
	causeReportTitle = "Recurring costs\n"
	causeNoRows      = "no recurring cost in the window"
)

// runStatsCauses prints the recurring costs against the window before (SCENARIOS SF-92).
func runStatsCauses(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet(statsCmd+" "+statsCauses, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rng := fs.String("range", "", "the window, e.g. 24h or 7d (default 7d)")
	project := fs.String("project", "", "only this project")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v", err)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("stats causes takes no argument: %s", statsUsage)
	}
	c, err := daemonClient(g, statsCmd)
	if err != nil {
		return err
	}
	a, err := c.StatsCauses(ctx, *rng, *project)
	if err != nil {
		return fmt.Errorf("stats causes: %w", err)
	}
	scope := reportAllProject
	if a.Project != "" {
		scope = "project " + a.Project
	}
	out.Printf("recurring costs %s to %s UTC (%s), %s\n", a.From.UTC().Format(reportTimeLayout),
		a.To.UTC().Format(reportTimeLayout), a.Range, scope)
	answers := "no answer counted yet"
	if a.AnswersFrom != nil {
		answers = "answers counted since " + a.AnswersFrom.UTC().Format(reportTimeLayout)
	}
	out.Printf("gated tasks %d, before %d; %s\n", a.Gated, a.PreviousGated, answers)
	if len(a.Rows) == 0 {
		out.Println(causeNoRows)
		return nil
	}
	out.Printf("%s", causeTable(a.Rows, ""))
	return nil
}

func causeTable(rows []wire.StatsCauseRow, indent string) string {
	cells := [][]string{{"Key", "Tasks", "Per 100", "Before", "Per 100", "Status"}}
	rate := func(v *float64) string {
		if v == nil {
			return reportNone
		}
		return fmt.Sprintf("%.1f", *v)
	}
	for _, r := range rows {
		cells = append(cells, []string{r.Key, fmt.Sprint(r.Tasks), rate(r.Rate), fmt.Sprint(r.PreviousTasks),
			rate(r.PreviousRate), r.Status})
	}
	return table(cells, indent)
}

// renderCauseBlock is the report section of the first recurring costs; a failed read prints there (SCENARIOS SF-92).
func renderCauseBlock(a wire.StatsCauses, err error) string {
	switch {
	case err != nil:
		return causeReportTitle + "  not read: " + err.Error() + "\n"
	case len(a.Rows) == 0:
		return causeReportTitle + "  none\n"
	}
	return causeReportTitle + causeTable(a.Rows[:min(len(a.Rows), causeReportRows)], "  ")
}
