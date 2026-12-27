package intake

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// The codes of the thin-task findings (SCENARIOS IN-14).
const (
	WarnNoScope   = "no_allowed_paths"
	WarnShortText = "short_text"
	WarnNoTests   = "no_tests"
	WarnNoDocs    = "no_docs"
	WarnNoModel   = "no_recommended_model"
	// WarnDefaultScope is the notice, no finding, that the project's default_allowed_paths scoped the task (IN-22).
	WarnDefaultScope = "default_allowed_paths"
	// WarnAfterDone and WarnPathMissing are findings on an after id and an allowed path (SCENARIOS IN-28).
	WarnAfterDone   = "after_done"
	WarnPathMissing = "path_missing"
	// WarnPathsUnchecked is the notice that the tracked files were unreadable, so no path was checked.
	WarnPathsUnchecked = "paths_unchecked"
	// WarnTooWide and WarnNoTestTarget are findings of a weak worker kind only (SCENARIOS IN-31).
	WarnTooWide      = "too_wide"
	WarnNoTestTarget = "no_test_target"
	// WarnRerouted is the notice that the task left the project's weak kind for the default one (IN-32).
	WarnRerouted = "weak_rerouted"
)

// IsNotice reports whether code informs only: a notice is no finding and refuses nothing.
func IsNotice(code string) bool {
	return code == WarnDefaultScope || code == WarnPathsUnchecked || code == WarnRerouted
}

var (
	testsLine = regexp.MustCompile(`(?i)\b(tests?|testing|test-first)\b`)
	docsLine  = regexp.MustCompile(`(?i)\b(docs?|documentation|readme|spec|adr)\b`)
	modelLine = regexp.MustCompile(`(?i)recommended model`)
)

// findings lists what makes the owner task text thin; analyses and plans are not checked (SCENARIOS IN-14).
func (r TaskRequest) findings(ic config.Intake) []model.IntakeWarning {
	text := strings.TrimSpace(r.Task)
	if text == "" {
		return nil
	}
	var out []model.IntakeWarning
	add := func(code, format string, args ...any) {
		out = append(out, model.IntakeWarning{Code: code, Message: fmt.Sprintf(format, args...)})
	}
	if len(r.AllowedPaths) == 0 {
		add(WarnNoScope, "no allowed_paths; name the files the task may change (allowed_paths, --allow)")
	}
	if n := utf8.RuneCountInString(text); ic.MinTextChars > 0 && n < ic.MinTextChars {
		add(WarnShortText, "the text has %d characters; give the goal, the files and the behaviour, %d or more (intake.min_text_chars)",
			n, ic.MinTextChars)
	}
	if !anyLine(text, testsLine) {
		add(WarnNoTests, "no line names the tests; add a 'Tests:' line with what to cover")
	}
	if !anyLine(text, docsLine) {
		add(WarnNoDocs, "no line names the docs to update; add a 'Docs:' line with the files")
	}
	if !anyLine(text, modelLine) {
		add(WarnNoModel, "no 'Recommended model:' line; add one so the model fits the task")
	}
	return out
}

func anyLine(text string, re *regexp.Regexp) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if re.MatchString(line) {
			return true
		}
	}
	return false
}

// afterFinding reports a wait on a task that ended; a done earlier line of the same chain file is expected.
func afterFinding(id model.TaskID, dep model.Task) (model.IntakeWarning, bool) {
	var fix string
	switch {
	case dep.State == model.TaskDone && !earlierLine(dep.ID, id, dep.Project):
		fix = "is done, so there is nothing to wait for; drop it from after"
	case dep.State == model.TaskCanceled:
		fix = "is canceled, so it never completes; drop it from after or name its replacement"
	default:
		return model.IntakeWarning{}, false
	}
	return model.IntakeWarning{Code: WarnAfterDone, Message: fmt.Sprintf("after %q %s", dep.ID, fix)}, true
}

// earlierLine reports whether dep and id are lines of one chain file ("<project>-<file>-<line>"), dep first.
func earlierLine(dep, id model.TaskID, project string) bool {
	line := func(t model.TaskID) (string, int) {
		i := strings.LastIndex(string(t), "-")
		if i < 0 {
			return "", 0
		}
		n, err := strconv.Atoi(string(t)[i+1:])
		if err != nil {
			return "", 0
		}
		return string(t)[:i], n
	}
	depFile, depLine := line(dep)
	file, n := line(id)
	return depFile == file && strings.HasPrefix(file, project+"-") && depLine < n
}

// ThinError is the refusal of a task with findings: it wraps ErrInvalid and carries them and the task's lane.
type ThinError struct {
	Warnings []model.IntakeWarning
	Lane     string
	Strict   bool
	// Weak names the weak worker kind the task is not ready for; accepting the warnings does not queue it.
	Weak string
	// Stronger is the kind the weak refusal suggests; empty suggests none.
	Stronger string
}

// Error names every finding and the way out.
func (e *ThinError) Error() string {
	parts := make([]string, len(e.Warnings))
	for i, w := range e.Warnings {
		parts[i] = w.Code + ": " + w.Message
	}
	if e.Weak != "" {
		way := "fix them or split the task"
		if e.Stronger != "" {
			way = "fix them, name a stronger worker kind such as " + e.Stronger + " or split the task"
		}
		return fmt.Sprintf("%v: the task is not ready for the weak worker kind %s: %s; %s", ErrInvalid, e.Weak,
			strings.Join(parts, "; "), way)
	}
	what, out := "intake refuses a task with findings", "fix them; the CLI can queue it anyway with --accept-warnings"
	if e.Strict {
		what, out = "intake.strict refuses a thin task", "fix them or set intake.strict to false"
	}
	return fmt.Sprintf("%v: %s: %s; %s", ErrInvalid, what, strings.Join(parts, "; "), out)
}

// Unwrap makes a ThinError match ErrInvalid.
func (e *ThinError) Unwrap() error { return ErrInvalid }

// findingsOf is ws without its notices.
func findingsOf(ws []model.IntakeWarning) []model.IntakeWarning {
	var out []model.IntakeWarning
	for _, w := range ws {
		if !IsNotice(w.Code) {
			out = append(out, w)
		}
	}
	return out
}

// refuseThin is nil when ws holds no finding, or only findings the owner accepts in a project that is not strict.
// A rerouted task keeps its weak-only findings, and in a project that is not strict its thin ones too (IN-32).
func refuseThin(ws []model.IntakeWarning, lane string, strict, accept bool) error {
	rerouted := slices.ContainsFunc(ws, func(w model.IntakeWarning) bool { return w.Code == WarnRerouted })
	found := findingsOf(ws)
	if rerouted {
		found = slices.DeleteFunc(found, func(w model.IntakeWarning) bool {
			return slices.Contains(weakCodes, w.Code) || !strict && slices.Contains(thinTaskCodes, w.Code)
		})
	}
	if len(found) == 0 || (accept && !strict) {
		return nil
	}
	return &ThinError{Warnings: found, Lane: lane, Strict: strict}
}
