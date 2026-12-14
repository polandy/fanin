package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// Layout of the overview (see SCENARIOS ST-2).
const (
	overviewIndent = "  "
	overviewEmpty  = "-"
	// overviewDefaultModel names a model the task never chose: the worker kind's default ran.
	overviewDefaultModel = "(default)"
)

func init() {
	register(Command{
		Name:    "overview",
		Summary: "print the board per project: done this run, next, waiting for owner, ready for go, holds, decisions, backlog",
		Run:     runOverview,
	})
}

func runOverview(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if g.DaemonURL == "" {
		return cli.Usagef("overview needs the daemon URL; set --daemon-url or $%s", envURL)
	}
	snap, err := client.New(g.DaemonURL, g.Token, nil).Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("overview: read the snapshot from %s: %w", g.DaemonURL, err)
	}
	for _, p := range args {
		if !slices.Contains(snap.Projects, p) {
			return fmt.Errorf("overview: project %q is not in the config or the store; known: %s",
				p, strings.Join(snap.Projects, ", "))
		}
	}
	for _, l := range append(limitLines(snap.ForgeLimits), quotaLines(snap.ModelLimits)...) {
		out.Println(l)
	}
	if l := deployLine(snap.Deploy); l != "" {
		out.Println(l)
	}
	for _, b := range snap.Board {
		if len(args) == 0 || slices.Contains(args, b.Project) {
			out.Printf("%s", renderBoard(b))
			out.Printf("%s", renderMilestones(snap.Milestones, b.Project))
			out.Printf("%s", renderDecisions(snap.WorkerDecisions, b.Project))
			out.Printf("%s", renderTokens(snap.Tokens, b.Project))
			out.Printf("%s", renderTaskTokens(snap.TaskTokens, b.Project))
		}
	}
	return nil
}

// renderBoard renders one project's board as text.
func renderBoard(b wire.BoardProject) string {
	var sb strings.Builder
	sb.WriteString(b.Project + "\n")
	section := func(title string, n int, lines []string) {
		fmt.Fprintf(&sb, "%s%s (%d):\n", overviewIndent, title, n)
		if len(lines) == 0 {
			lines = []string{overviewEmpty}
		}
		for _, l := range lines {
			sb.WriteString(overviewIndent + overviewIndent + l + "\n")
		}
	}
	section("done this run", b.Done.Count, taskLines(b.Done.Newest))
	section("next", len(b.Next), taskLines(b.Next))
	if len(b.Queue) > 0 {
		section("start order", len(b.Queue), queueLines(b.Queue))
	}
	section("waiting for owner", len(b.Waiting), taskLines(b.Waiting))
	planned, stuck := waitLines(slices.Concat(b.Next, b.Waiting))
	if len(planned)+len(stuck) > 0 {
		section("waiting as "+string(model.WaitPlanned), len(planned), planned)
		section(string(model.WaitStuck), len(stuck), stuck)
	}
	var ready []string
	for _, r := range b.Ready {
		ready = append(ready, fmt.Sprintf("#%d %s %s: %s", r.PR, r.ID, r.Title, r.Verdict))
	}
	section("ready for go", len(b.Ready), ready)
	var holds []string
	for _, h := range b.Holds {
		line := fmt.Sprintf("%s hold %s: %s", h.Kind, h.ID, h.Reason)
		if h.FixTask != "" {
			line += " (fix " + h.FixTask + ")"
		}
		line += holdScopeNote(h)
		if h.PR > 0 {
			line += fmt.Sprintf(" (waits for #%d)", h.PR)
		}
		holds = append(holds, line+"; lift with: fanin hold lift "+h.ID)
	}
	section("holds", len(b.Holds), holds)
	section("decisions", len(b.Decisions), taskLines(b.Decisions))
	if b.IntakeWarned > 0 {
		fmt.Fprintf(&sb, "%sintake warnings (%d): queued tasks with thin text; see the task view\n", overviewIndent, b.IntakeWarned)
	}
	if len(b.Backlog) > 0 {
		ideas := slices.Clone(b.Backlog)
		for i := range ideas {
			ideas[i].State = ""
		}
		section(string(model.TaskBacklog), len(ideas), taskLines(ideas))
	}
	return sb.String()
}

// waitLines lists the blocked tasks by wait class, each with what it waits behind (SCENARIOS BR-10). A blocked task
// without a wait kind counts as stuck: nothing says it ends by itself.
func waitLines(tasks []wire.BoardTask) (planned, stuck []string) {
	for _, t := range tasks {
		if !t.Blocked {
			continue
		}
		line := t.ID + " " + t.Title
		switch {
		case t.WaitOn != "":
			line += ": behind " + t.WaitOn
		case t.Reason != "":
			line += ": " + t.Reason
		}
		if t.WaitKind == string(model.WaitPlanned) {
			planned = append(planned, line)
		} else {
			stuck = append(stuck, line)
		}
	}
	return planned, stuck
}

// renderDecisions renders the project's open worker decisions with the commands that review them (SCENARIOS OA-42).
func renderDecisions(ds []wire.Decision, project string) string {
	var lines []string
	// A stable sort keeps the daemon's order inside each group.
	ds = slices.SortedStableFunc(slices.Values(ds), func(a, b wire.Decision) int {
		return cmp.Compare(boolRank(b.Important), boolRank(a.Important))
	})
	for _, d := range ds {
		if d.Project != project || d.State != string(model.DecisionOpen) {
			continue
		}
		chosen := ""
		if d.Chosen >= 1 && d.Chosen <= len(d.Options) {
			chosen = d.Options[d.Chosen-1].Label
		}
		line := fmt.Sprintf("%s %s: %s -> %s (%s); fanin decision confirm %s | overturn %s --text ...",
			d.ID, d.TaskID, d.Question, chosen, d.Why, d.ID, d.ID)
		if d.Important {
			line = decisionImportant + " " + line
		}
		lines = append(lines, line)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%sworker decisions to review (%d):\n", overviewIndent, len(lines))
	if len(lines) == 0 {
		lines = []string{overviewEmpty}
	}
	for _, l := range lines {
		sb.WriteString(overviewIndent + overviewIndent + l + "\n")
	}
	return sb.String()
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func taskLines(tasks []wire.BoardTask) []string {
	var out []string
	for _, t := range tasks {
		line := t.ID + " " + t.Title
		var notes []string
		if t.Blocked {
			notes = append(notes, "blocked")
		}
		if t.Priority != "" {
			notes = append(notes, "priority "+t.Priority)
		}
		if t.FixLane {
			notes = append(notes, "fix lane")
		}
		if t.State != "" && t.State != string(model.TaskDone) && t.State != string(model.TaskQueued) {
			notes = append(notes, t.State)
		}
		if t.QuestionID != "" {
			notes = append(notes, "question "+t.QuestionID)
		}
		if len(notes) > 0 {
			line += " [" + strings.Join(notes, ", ") + "]"
		}
		if t.Reason != "" {
			line += ": " + t.Reason
		}
		out = append(out, line)
	}
	return out
}

// renderTokens renders the project's token totals, or nothing when it has none (SCENARIOS OB-6).
func renderTokens(totals []wire.TokenTotal, project string) string {
	var sb strings.Builder
	n := 0
	for _, g := range totals {
		if g.Project != project {
			continue
		}
		if n == 0 {
			fmt.Fprintf(&sb, "%stokens (billable-weighted):\n", overviewIndent)
		}
		n++
		mdl := g.Model
		if mdl == "" {
			mdl = overviewDefaultModel
		}
		fmt.Fprintf(&sb, "%s%s%s %s %s: %d calls, input %d, cache creation %d, cache read %d, output %d, billable %d",
			overviewIndent, overviewIndent, g.Shape, mdl, g.Phase, g.Calls, g.Input, g.CacheCreation, g.CacheRead,
			g.Output, g.Billable)
		if g.Missing > 0 {
			fmt.Fprintf(&sb, ", %d MISSING usage reading", g.Missing)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// queueLines renders the board's start order: position, task, priority, rank and why it waits (SCENARIOS CH-42).
func queueLines(queue []wire.QueueTask) []string {
	var out []string
	for _, t := range queue {
		line := fmt.Sprintf("%d. %s %s (%s, rank %d)", t.Position, t.ID, t.Title, t.Priority, t.Rank)
		if t.Reason != "" {
			line += ": " + t.Reason
		}
		out = append(out, line)
	}
	return out
}
