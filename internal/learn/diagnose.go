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
	keyOwner  = "owner:"
	keyAnswer = "answer:"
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

// ProjectTasks is the distinct tasks of one project behind a key.
type ProjectTasks struct {
	Project string
	Tasks   int
}

// DiagnoseEvent is one event of the key: its task, time and question text or owner command.
type DiagnoseEvent struct {
	TaskID model.TaskID
	At     time.Time
	Text   string
}

// DiagnoseVars fill the diagnosis template; Events are newest first.
type DiagnoseVars struct {
	Key       string
	Count     int
	Threshold int
	Window    time.Duration
	Projects  []ProjectTasks
	Events    []DiagnoseEvent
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
		lines = []string{"- none readable"}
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
