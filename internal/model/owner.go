package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The bounds on an owner question's options; a dialog's options are keys 1-9, so it may have more.
const (
	MinOptions       = 2
	MaxOptions       = 4
	MaxDialogOptions = 9
)

// ErrInvalidQuestion is returned for an owner question the owner could not answer by picking an option.
var ErrInvalidQuestion = errors.New("model: invalid owner question")

// AnsweredBy names who closed an owner question.
type AnsweredBy string

// Who closes a question (SCENARIOS UI-10).
const (
	// AnsweredByOwner is the owner's answer through fanin.
	AnsweredByOwner AnsweredBy = "owner"
	// AnsweredByPane is an answer typed in the worker's pane.
	AnsweredByPane AnsweredBy = "pane"
	// AnsweredByFanin is fanin's own close of a question that no longer applies.
	AnsweredByFanin AnsweredBy = "fanin"
)

// Valid reports whether b is one of the known answerers.
func (b AnsweredBy) Valid() bool {
	return b == AnsweredByOwner || b == AnsweredByPane || b == AnsweredByFanin
}

// QuestionKind says how a question reached the owner and how the answer goes back to the worker.
type QuestionKind string

// The question kinds.
const (
	// QuestionTranscript is asked in the worker's output; the answer goes in as a prompt (see SCENARIOS OA-2).
	QuestionTranscript QuestionKind = "transcript"
	// QuestionDialog is a dialog in the worker's pane; only an option number is pressed (see SCENARIOS OA-1, AW-9).
	QuestionDialog QuestionKind = "dialog"
	// QuestionPlan asks the owner to approve a plan revision; the scheduler reads the answer (see SCENARIOS PL-3).
	QuestionPlan QuestionKind = "plan"
	// QuestionStuck asks the owner what becomes of a task that stopped; the answer runs an owner command (see
	// SCENARIOS OA-13, OA-15).
	QuestionStuck QuestionKind = "stuck"
	// QuestionTool is asked through the worker's fanin_ask tool; the answer is its tool result (see SCENARIOS AW-24).
	QuestionTool QuestionKind = "tool"
	// QuestionStalled asks the owner about a project whose loop sat idle with ready tasks; the answer only
	// acknowledges it (see SCENARIOS WD-13).
	QuestionStalled QuestionKind = "stalled"
	// QuestionParked asks the owner about the parked PR ceiling or a parked fix-lane task; any answer but
	// ParkedKeep queues the parked fix-lane task (see SCENARIOS CH-8).
	QuestionParked QuestionKind = "parked"
	// QuestionMockup asks the owner to approve a mockup before its PR merges; approve and reject run owner commands,
	// request changes prompts the worker with the owner's text (see SCENARIOS MG-13).
	QuestionMockup QuestionKind = "mockup"
	// QuestionGated asks the owner about a gating task whose PR is green but waits for the go, or is stuck; the
	// answer is an acknowledgement; the go itself is fanin go (see SCENARIOS MG-15, MG-16).
	QuestionGated QuestionKind = "gated"
	// QuestionBlocker asks the owner one targeted question about an owner-decision blocker of a review; the PR is
	// parked until the owner acts (see SCENARIOS OC-29).
	QuestionBlocker QuestionKind = "blocker"
	// QuestionScope is a worker's tool question about a red fanin/scope; its ScopeWiden option adds the question's
	// WidenPaths to the task's allowed_paths (see SCENARIOS SC-3).
	QuestionScope QuestionKind = "scope"
)

// QuestionMilestone asks the owner to start a milestone or to approve its acceptance report and release; the
// answer moves the milestone (see SCENARIOS MS-3, MS-7).
const QuestionMilestone QuestionKind = "milestone"

// GatedGo is the label of the option of a gated question that gives the go for the question's Head (SCENARIOS MG-34).
const GatedGo = "Go"

// GatedSendBack is the label of the free-text option of a gated question that sends the PR back to its worker with
// the owner's text as a finding; it never merges and is no go (SCENARIOS MG-51).
const GatedSendBack = "Send it back"

// ScopeWiden is the label of the option of a scope question that widens allowed_paths by the question's paths.
const ScopeWiden = "Widen allowed_paths"

// ScopeLeave is the label of the option of fanind's scope question that leaves allowed_paths as it is (SCENARIOS SC-6).
const ScopeLeave = "Leave as is"

// ScopeHinted is fanin's own close of a scope question once its project treats allowed_paths as a hint (SCENARIOS
// SC-60).
const ScopeHinted = "superseded: allowed_paths is only a hint in this project now (scope_mode: advise); change the files " +
	"the task needs and go on"

// ParkedKeep is the label of the option of a parked question that leaves the task and the project as they are.
const ParkedKeep = "Keep waiting"

// QuestionPermission is a permission prompt of the worker that its project's allowlist does not cover; the answer
// goes back as the permission hook's decision (see SCENARIOS PM-4).
const QuestionPermission QuestionKind = "permission"

// AnswerInResult reports whether the answer to a question of kind k travels back in a tool or hook result, so that
// nothing is typed into the worker's pane.
func (k QuestionKind) AnswerInResult() bool {
	return k == QuestionTool || k == QuestionPermission || k == QuestionScope
}

// QuestionLearn tells the owner that a learn task waits in the backlog for learn.allowed_paths; the answer only
// acknowledges it (see SCENARIOS LR-6).
const QuestionLearn QuestionKind = "learn"

// AllQuestionKinds lists every QuestionKind.
var AllQuestionKinds = []QuestionKind{QuestionTranscript, QuestionDialog, QuestionPlan, QuestionStuck, QuestionTool, QuestionPermission, QuestionStalled, QuestionParked, QuestionMockup, QuestionGated, QuestionBlocker, QuestionScope, QuestionMilestone, QuestionLearn, QuestionBudget}

// ParseQuestionKind reads a stored question kind; an unknown value is ErrUnknownValue.
func ParseQuestionKind(s string) (QuestionKind, error) {
	return parse("question kind", s, AllQuestionKinds)
}

// Option is one answer the owner can pick, with what picking it causes.
type Option struct {
	Label       string
	Description string
	// FreeText marks an option that takes text: a dialog option that opens a text field, or a mockup's request changes.
	FreeText bool
}

// FreeTextLabels are the labels of the dialog options that open a text field.
var FreeTextLabels = []string{"Type something.", "Chat about this", "Type something else"}

// The options of a question about a dialog page that no option number answers; neither presses a key (AW-70).
const (
	PaneAnswered  = "Answered in the pane"
	PaneLookAgain = "Look at the pane again"
)

// RecommendedMark is how a worker marks the option it recommends in a dialog label.
const RecommendedMark = "(Recommended)"

// PaneOnly reports whether q asks for an answer in the worker's pane, so its own answer reaches no worker.
func (q OwnerQuestion) PaneOnly() bool {
	return q.Kind == QuestionDialog && len(q.Options) == 2 && q.Options[0].Label == PaneAnswered &&
		q.Options[1].Label == PaneLookAgain
}

// OwnerQuestion is a decision a task waits for while it is needs_owner.
type OwnerQuestion struct {
	ID      string
	TaskID  TaskID
	RunID   RunID
	Project string
	Kind    QuestionKind
	// AllowText lets the owner answer with free text instead of an option number; never for a dialog.
	AllowText bool
	// Question stands on its own: the project, what is asked and why.
	Question string
	Options  []Option
	// WidenPaths are the globs the worker names on a scope question; the ScopeWiden option adds them.
	WidenPaths []string
	// Cause says why the task stops; fanin auto-answers only a StopTransient question, and never recommends a
	// plain retry or resume for another.
	Cause StopCause
	// Arbiter marks a question raised from an arbiter ruling; only its events carry it, no column stores it.
	Arbiter bool
	// Head is the PR head a gated question was asked for; its GatedGo answer binds the go to it (SCENARIOS MG-34).
	Head string
	// Recommended is the index into Options of the asker's recommendation.
	Recommended int
	// TaskRevision is the task's revision when the question was asked; an answer names it (see SCENARIOS OA-9).
	TaskRevision int64
	// Answer is the picked option's label or the owner's free text; empty while open.
	Answer     string
	AskedAt    time.Time
	AnsweredAt time.Time
	// AnsweredBy is who closed the question; empty while open and for rows answered before it was recorded.
	AnsweredBy AnsweredBy
}

// Binding reports whether q is a scope question the owner (or the worker's pane) answered with something other than
// the widen option: its answer binds every later run of the task (SCENARIOS SC-28).
func (q OwnerQuestion) Binding() bool {
	return q.Kind == QuestionScope && q.Answer != "" && q.Answer != ScopeWiden &&
		(q.AnsweredBy == AnsweredByOwner || q.AnsweredBy == AnsweredByPane)
}

// Validate checks kind, text, MinOptions..MaxOptions (MaxDialogOptions for a dialog) distinct options, recommendation.
func (q OwnerQuestion) Validate() error {
	if _, err := ParseQuestionKind(string(q.Kind)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidQuestion, err)
	}
	if _, err := ParseStopCause(string(q.Cause)); err != nil {
		return fmt.Errorf("%w: %w; give the question the cause its task stops for", ErrInvalidQuestion, err)
	}
	if q.Kind == QuestionDialog && q.AllowText {
		return fmt.Errorf("%w: a dialog takes only an option number; clear AllowText", ErrInvalidQuestion)
	}
	if strings.TrimSpace(q.Question) == "" {
		return fmt.Errorf("%w: empty question; state what the owner decides", ErrInvalidQuestion)
	}
	limit := MaxOptions
	if q.Kind == QuestionDialog {
		limit = MaxDialogOptions
	}
	if n := len(q.Options); n < MinOptions || n > limit {
		return fmt.Errorf("%w: %d options; give %d to %d", ErrInvalidQuestion, n, MinOptions, limit)
	}
	seen := make(map[string]bool, len(q.Options))
	for i, o := range q.Options {
		label := strings.TrimSpace(o.Label)
		if label == "" {
			return fmt.Errorf("%w: option %d has no label", ErrInvalidQuestion, i)
		}
		if seen[label] {
			return fmt.Errorf("%w: option label %q appears twice; make labels distinct", ErrInvalidQuestion, label)
		}
		seen[label] = true
	}
	if err := q.validateScope(); err != nil {
		return err
	}
	if q.Recommended < 0 || q.Recommended >= len(q.Options) {
		return fmt.Errorf("%w: recommended %d; pick an option index from 0 to %d",
			ErrInvalidQuestion, q.Recommended, len(q.Options)-1)
	}
	return nil
}

// validateScope checks that a scope question names paths and has the ScopeWiden option, and no other kind has paths.
func (q OwnerQuestion) validateScope() error {
	if q.Kind != QuestionScope {
		if len(q.WidenPaths) > 0 {
			return fmt.Errorf("%w: widen paths on a %s question; only a %s question takes them", ErrInvalidQuestion,
				q.Kind, QuestionScope)
		}
		return nil
	}
	if len(q.WidenPaths) == 0 {
		return fmt.Errorf("%w: a %s question names no paths; give the globs to add to allowed_paths",
			ErrInvalidQuestion, QuestionScope)
	}
	if !slices.ContainsFunc(q.Options, func(o Option) bool { return o.Label == ScopeWiden }) {
		return fmt.Errorf("%w: a %s question needs an option labelled %q", ErrInvalidQuestion, QuestionScope,
			ScopeWiden)
	}
	return nil
}
