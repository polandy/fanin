package milestone

import (
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// maxTitleRunes caps the title of a task fanin queues for a milestone.
const maxTitleRunes = 80

// The texts the acceptance agent ends its run with (SCENARIOS MS-5, MS-6).
const acceptanceContract = `Report:
- Write the report as a file in the repository's docs or as a link the owner can open, and name it in your result.
- Every test passes: end with result "nothing" and the report's path or link plus a one-line summary as the text.
- A test fails: file one issue with the report and end with result "issue"; the result text is the failures, one
  short sentence each, separated by ";". fanin queues one fix task per failure into this milestone.
- Never fix code yourself; this run only tests.`

func title(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if r := []rune(line); len(r) > maxTitleRunes {
		return string(r[:maxTitleRunes])
	}
	return line
}

// taskList writes one line per member task: id, state, size and title.
func taskList(tasks []model.Task) string {
	var b strings.Builder
	for _, t := range tasks {
		if model.MilestoneRole(t) != "" {
			continue
		}
		fmt.Fprintf(&b, "- %s [%s, %s] %s\n", t.ID, t.State, sizeOf(t), t.Title)
	}
	return b.String()
}

func sizeOf(t model.Task) model.Size {
	if t.Size == "" {
		return model.SizeM
	}
	return t.Size
}

// ForecastText renders a forecast in days; no throughput is "no forecast".
func ForecastText(days float64) string {
	if days < 0 {
		return "no forecast"
	}
	return fmt.Sprintf("~%.1f days", days)
}

func startQuestion(m model.Milestone, members []model.Task, p model.MilestoneProgress) string {
	return fmt.Sprintf("Project %s: start milestone %s %q?\n\nGoal: %s\n\nTasks (%d, %d size points, forecast %s):\n%s"+
		"\nRecommendation: start; the goal and the task list are the increment's scope.", m.Project, m.ID, m.Title,
		m.Goal, len(members), p.PointsLeft, ForecastText(p.ForecastDays), taskList(members))
}

func acceptQuestion(m model.Milestone, report string, passed bool) string {
	rec := "Recommendation: approve; the acceptance passed, the release follows."
	if !passed {
		rec = "Recommendation: request changes; the acceptance ended without a verdict."
	}
	return fmt.Sprintf("Project %s: accept milestone %s %q and release it?\n\nGoal: %s\n\nAcceptance report: %s\n"+
		"Failed acceptance rounds: %d\n\n%s", m.Project, m.ID, m.Title, m.Goal, report, m.Rounds, rec)
}

func acceptancePrompt(instructions string, m model.Milestone, tasks []model.Task) string {
	return fmt.Sprintf("Acceptance test of milestone %s %q of project %s.\n\nGoal: %s\n\nMerged tasks:\n%s\n%s\n\n%s",
		m.ID, m.Title, m.Project, m.Goal, taskList(tasks), strings.TrimSpace(instructions), acceptanceContract)
}

func releasePrompt(instructions string, m model.Milestone) string {
	return fmt.Sprintf("Release milestone %s %q of project %s.\n\nGoal: %s\nAcceptance report: %s\n\n%s\n\n"+
		"Title the PR as a Conventional Commit of type release, e.g. \"release: %s\"; it merges only on the owner's go.",
		m.ID, m.Title, m.Project, m.Goal, m.Report, strings.TrimSpace(instructions), m.Title)
}

func fixPrompt(m model.Milestone, text, source string) string {
	return fmt.Sprintf("Fix for milestone %s %q of project %s, found by %s:\n\n%s\n\nMilestone goal: %s",
		m.ID, m.Title, m.Project, source, strings.TrimSpace(text), m.Goal)
}

// failures splits an acceptance result text into its failures, separated by ";".
func failures(text string) []string {
	var out []string
	for item := range strings.SplitSeq(text, ";") {
		if item = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(item), "- ")); item != "" {
			out = append(out, item)
		}
	}
	return out
}
