package learn

import (
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// The limits of the diagnosis route (SCENARIOS LR-24 to LR-26).
const (
	// RouteThreshold is the distinct tasks of one key that make it eligible.
	RouteThreshold = 10
	// RouteMaxOpen is the open diagnosis rows over all keys.
	RouteMaxOpen = 1
	// RoutePerWeek is the diagnosis rows created in the last RouteWeek.
	RoutePerWeek = 2
	// RouteWeek is the span RoutePerWeek counts in.
	RouteWeek = 7 * 24 * time.Hour
	// MaxDiagnoseEvents is the newest events a diagnosis text quotes.
	MaxDiagnoseEvents = 8
	// DiagnoseModel is the model of a diagnosis task.
	DiagnoseModel = "opus"
)

// The reasons a skipped route trigger logs.
const (
	SkipOpen     = "limit_open"
	SkipWeek     = "limit_week"
	SkipCooldown = "cooldown"
)

// The owner workaround kinds and the answer causes the route reads; the owner's priorities never are a signal.
var (
	routeOwnerKinds = []string{model.InterventionTaskScopeAdd, model.InterventionTaskResume,
		model.InterventionTaskCancelReplace, model.InterventionHoldLift, model.InterventionHoldFix,
		model.InterventionAnswerOffRecommendation}
	routeAnswerSkip = []string{"mockup", "plan", "milestone", "permission", "gated", "learn"}
)

const (
	noneReadable = "- none readable"
	keyOwner     = "owner:"
	keyAnswer    = "answer:"
)

// RouteSignal reports whether the recurring cost key is one the diagnosis route reads.
func RouteSignal(key string) bool {
	if kind, ok := strings.CutPrefix(key, keyOwner); ok {
		return slices.Contains(routeOwnerKinds, kind)
	}
	rest, ok := strings.CutPrefix(key, keyAnswer)
	if !ok {
		return false
	}
	cause, answer, ok := strings.Cut(rest, ":")
	return ok && answer != "" && !slices.Contains(routeAnswerSkip, cause)
}

// DiagnoseTitle is the title of the diagnosis task of key.
func DiagnoseTitle(key string) string { return "learn: diagnose the recurring " + key }

//go:embed diagnose.md
var diagnoseTemplate string

// DiagnoseVars fill the diagnosis template; Events are newest first.
type DiagnoseVars struct {
	Key       string
	Count     int
	Threshold int
	Window    time.Duration
	Projects  []model.CauseProject
	Events    []model.CauseEvent
}

// DiagnoseText renders the diagnosis task text and counts the excerpts left out as secret-like (SCENARIOS LR-24).
func DiagnoseText(v DiagnoseVars) (string, int) {
	var lines []string
	dropped := 0
	for _, e := range v.Events[:min(len(v.Events), MaxDiagnoseEvents)] {
		ex, ok := Excerpt(e.Text)
		if !ok {
			dropped++
			continue
		}
		lines = append(lines, fmt.Sprintf("- task %s, %s: %s", e.TaskID, e.At.UTC().Format(timeLayout), ex))
	}
	if len(lines) == 0 {
		lines = []string{noneReadable}
	}
	projects := make([]string, 0, len(v.Projects))
	for _, p := range v.Projects {
		projects = append(projects, p.Project+" "+strconv.Itoa(p.Tasks))
	}
	note := ""
	if dropped > 0 {
		note = fmt.Sprintf(" %d excerpt(s) were left out because they still looked like a secret after redaction.", dropped)
	}
	return strings.NewReplacer("{{KEY}}", v.Key, "{{COUNT}}", strconv.Itoa(v.Count),
		"{{THRESHOLD}}", strconv.Itoa(v.Threshold), "{{WINDOW}}", Span(v.Window), "{{PROJECTS}}",
		strings.Join(projects, ", "), "{{DROPPED}}", note, "{{EVIDENCE}}", strings.Join(lines, "\n")).
		Replace(diagnoseTemplate), dropped
}

// RouteOwn is why the rows of key forbid a new diagnosis at now: SkipOpen for a row that has not ended, SkipCooldown
// for one that ended or merged within window, "" when none does (SCENARIOS LR-25).
func RouteOwn(rows []model.LearnRow, key string, now time.Time, window time.Duration) string {
	own := slices.DeleteFunc(slices.Clone(rows), func(r model.LearnRow) bool { return string(r.Cause) != key })
	switch st, _ := Decide(own, now, window); st {
	case Open:
		return SkipOpen
	case Cooldown:
		return SkipCooldown
	}
	return ""
}

// RouteLimit is the limit that stops any new diagnosis at now over all keys: SkipOpen or SkipWeek, "" when none.
func RouteLimit(rows []model.LearnRow, now time.Time) string {
	open, week := 0, 0
	for _, r := range rows {
		if !r.State.Terminal() && r.State != model.TaskFailed {
			open++
		}
		if r.CreatedAt.After(now.Add(-RouteWeek)) {
			week++
		}
	}
	switch {
	case open >= RouteMaxOpen:
		return SkipOpen
	case week >= RoutePerWeek:
		return SkipWeek
	}
	return ""
}
