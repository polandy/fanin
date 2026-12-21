package intake

import (
	"fmt"
	"regexp"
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
)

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
		add(WarnNoScope, "no allowed_paths; name the files the task may change with --allow")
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

// ThinError is the strict refusal of a thin task: it wraps ErrInvalid and carries the findings and the task's lane.
type ThinError struct {
	Warnings []model.IntakeWarning
	Lane     string
}

// Error names every finding.
func (e *ThinError) Error() string {
	parts := make([]string, len(e.Warnings))
	for i, w := range e.Warnings {
		parts[i] = w.Code + ": " + w.Message
	}
	return fmt.Sprintf("%v: intake.strict refuses a thin task: %s; fix them or set intake.strict to false", ErrInvalid,
		strings.Join(parts, "; "))
}

// Unwrap makes a ThinError match ErrInvalid.
func (e *ThinError) Unwrap() error { return ErrInvalid }

// refuseThin is the strict check: any finding refuses the task and names each one.
func refuseThin(ws []model.IntakeWarning, lane string) error {
	return &ThinError{Warnings: ws, Lane: lane}
}
