package learn

import (
	_ "embed"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// MaxEvaluations is how many evaluations may find one learn fix or lessons entry inconclusive before it stays so.
const MaxEvaluations = 3

// Rate is the reds of one cause over the tasks that ran in the same span.
type Rate struct {
	Reds, Tasks int
}

// Evaluate compares the rate after a fix with the rate before it (SCENARIOS LR-10): inconclusive while fewer than
// minTasks tasks ran after it, effective when the reds per task fell by at least minDrop percent, else ineffective.
// A span before the fix with no task counts as one task.
func Evaluate(before, after Rate, minTasks, minDrop int) model.LearnVerdict {
	if after.Tasks < minTasks || after.Tasks <= 0 {
		return model.VerdictInconclusive
	}
	// after.Reds/after.Tasks <= before.Reds/max(before.Tasks,1) * (100-minDrop)/100, without division.
	if after.Reds*max(before.Tasks, 1)*100 <= before.Reds*after.Tasks*(100-minDrop) {
		return model.VerdictEffective
	}
	return model.VerdictIneffective
}

// Due reports whether the evaluation after evaluations earlier inconclusive ones is due at now: one more full
// window has passed since merged (SCENARIOS LR-10).
func Due(merged time.Time, window time.Duration, evaluations int, now time.Time) bool {
	return !merged.IsZero() && !now.Before(merged.Add(time.Duration(evaluations+1)*window))
}

//go:embed followup.md
var followUpTemplate string

//go:embed revert.md
var revertTemplate string

// FollowUp fills the follow-up and revert templates.
type FollowUp struct {
	Vars
	// First is the fix that did not help; Second is the follow-up that did not help either, set for a revert.
	First, Second model.LearnRow
	// Before and After are the rates around the last fix.
	Before, After Rate
	// MinDrop is learn.min_drop, the drop in percent that was needed.
	MinDrop int
}

// FollowUpTitle is the title of the learn task that replaces an ineffective fix of cause.
func FollowUpTitle(cause model.RedCause) string {
	return "learn: replace the ineffective fix for recurring " + string(cause) + " reds"
}

// RevertTitle is the title of the learn task that reverts two ineffective fixes of cause.
func RevertTitle(cause model.RedCause) string {
	return "learn: revert the ineffective fixes for recurring " + string(cause) + " reds"
}

// FollowUpText renders the follow-up task text after an ineffective fix and how many evidence excerpts it dropped
// (SCENARIOS LR-11).
func FollowUpText(f FollowUp) (string, int) { return f.text(followUpTemplate) }

// RevertText renders the revert task text after a second ineffective fix (SCENARIOS LR-12).
func RevertText(f FollowUp) (string, int) { return f.text(revertTemplate) }

func (f FollowUp) text(tmpl string) (string, int) {
	lines, dropped := VerdictLines(f.Evidence)
	ev := strings.Join(lines, "\n")
	if ev == "" {
		ev = "- none readable"
	}
	note := ""
	if dropped > 0 {
		note = " " + strconv.Itoa(dropped) + " excerpt(s) were left out because they still looked like a secret after redaction."
	}
	paths := "the paths learn.allowed_paths names"
	if len(f.AllowedPaths) > 0 {
		paths = strings.Join(f.AllowedPaths, ", ")
	}
	return strings.NewReplacer("{{CAUSE}}", string(f.Cause), "{{PROJECT}}", f.Project,
		"{{THRESHOLD}}", strconv.Itoa(f.Threshold), "{{PATHS}}", paths, "{{DROPPED}}", note, "{{EVIDENCE}}", ev,
		"{{BEFORE_REDS}}", strconv.Itoa(f.Before.Reds), "{{BEFORE_TASKS}}", strconv.Itoa(f.Before.Tasks),
		"{{AFTER_REDS}}", strconv.Itoa(f.After.Reds), "{{AFTER_TASKS}}", strconv.Itoa(f.After.Tasks),
		"{{DROP}}", drop(f.Before, f.After), "{{MIN_DROP}}", strconv.Itoa(f.MinDrop)+" percent",
		"{{FIRST_TASK}}", string(f.First.TaskID), "{{FIRST_PR}}", prRef(f.First), "{{FIRST_COMMIT}}", commit(f.First),
		"{{SECOND_TASK}}", string(f.Second.TaskID), "{{SECOND_PR}}", prRef(f.Second),
		"{{SECOND_COMMIT}}", commit(f.Second)).Replace(tmpl), dropped
}

func prRef(r model.LearnRow) string {
	if r.PR > 0 {
		return " (PR #" + strconv.Itoa(r.PR) + ")"
	}
	return ""
}

func commit(r model.LearnRow) string {
	if r.MergeCommit == "" {
		return "unknown (merged outside fanin)"
	}
	return r.MergeCommit
}

// drop is the fall of the reds per task from before to after in percent, "none" when they did not fall.
func drop(before, after Rate) string {
	if before.Reds == 0 || after.Tasks == 0 {
		return "none"
	}
	b := float64(before.Reds) / float64(max(before.Tasks, 1))
	a := float64(after.Reds) / float64(after.Tasks)
	if a >= b {
		return "none"
	}
	return strconv.Itoa(int((b-a)/b*100)) + " percent"
}
