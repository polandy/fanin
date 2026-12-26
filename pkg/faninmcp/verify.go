package faninmcp

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Outcome is the verdict of one fanin_verify call.
type Outcome string

// The verify outcomes (SCENARIOS AW-17, AW-18, AW-19).
const (
	OutcomePass    Outcome = "pass"
	OutcomeFail    Outcome = "fail"
	OutcomeTimeout Outcome = "timeout"
	OutcomeBusy    Outcome = "busy"
)

// Outcomes lists every Outcome.
var Outcomes = []Outcome{OutcomePass, OutcomeFail, OutcomeTimeout, OutcomeBusy}

// Caps of a VerifyResult's Log: the last VerifyLogLines lines, at most VerifyLogBytes bytes of them.
const (
	VerifyLogLines = 60
	VerifyLogBytes = 6000
)

// VerifyPath is the daemon route that runs a run's verify tier.
func VerifyPath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/verify" }

// Verify is the input of fanin_verify; it takes no arguments, fanind knows the run's project and worktree.
type Verify struct{}

// VerifyResult is fanind's compact answer to a verify call.
type VerifyResult struct {
	Outcome Outcome `json:"outcome"`
	// Passed names the steps that passed, in order.
	Passed []string `json:"passed,omitempty"`
	// Step is the step that failed, timed out or found the host lease busy.
	Step string `json:"step,omitempty"`
	// Detail is one line on Step: its exit code, its time limit or the lease wait.
	Detail string `json:"detail,omitempty"`
	// Log is the end of Step's output, capped by VerifyLogLines and VerifyLogBytes.
	Log string `json:"log,omitempty"`
	// Note names the changed files outside an advisory scope; it never changes the outcome (SCENARIOS SC-57).
	Note string `json:"note,omitempty"`
}

// Text renders the result for the worker: one line, then the log excerpt of a failed step and the note.
func (r VerifyResult) Text() string { return withNote(r.text(), r.Note) }

// JoinNotes puts each note that is not empty on its own line.
func JoinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(n string) bool { return n == "" }), "\n")
}

// withNote is text with note on its own line, if there is one.
func withNote(text, note string) string {
	if note == "" {
		return text
	}
	return text + "\n" + note
}

func (r VerifyResult) text() string {
	if r.Outcome == OutcomePass {
		return fmt.Sprintf("verify %s: %s", r.Outcome, strings.Join(r.Passed, ", "))
	}
	head := fmt.Sprintf("verify %s at step %s (%s)", r.Outcome, r.Step, r.Detail)
	if len(r.Passed) > 0 {
		head += "; passed before: " + strings.Join(r.Passed, ", ")
	}
	if r.Log == "" {
		return head
	}
	return head + "\n" + r.Log
}
