package faninmcp

import (
	"fmt"
	"net/url"
)

// Caps of an Ask; fanind refuses a longer question, label or description.
const (
	AskQuestionCap    = 2000
	AskLabelCap       = 120
	AskDescriptionCap = 400
)

// askClosedHint tells the worker what to do once fanin closed its question without an owner answer.
const askClosedHint = "decide yourself, or report blocked with reason needs_decision"

// SpecHint follows an owner answer: an answer that decides behaviour belongs in the spec (SCENARIOS OA-66).
const SpecHint = "when this answer decides how the project behaves, write it into the spec or concept document of " +
	"the affected feature in your PR, as for a decision of your own"

// AskRoutineAnswer is the answer to a fanin_ask without an owner-only class; fanin opened no question.
const AskRoutineAnswer = "this is a routine question and fanin opened no question for the owner; decide it yourself with " +
	"your own recommendation, record it with fanin_decide (important: true for scope, a spec contradiction, costly rework, " +
	"an incompatible API or schema change or no clear recommendation) and go on, do not wait"

// AskScopeAllowedFmt is the answer to a scope question whose paths allowed_paths already covers; %s lists them.
const AskScopeAllowedFmt = "these paths are already in allowed_paths, so fanin opened no question: %s; go on with your work"

// AskScopeHintFmt is the answer to a scope question in a project whose allowed_paths are a hint; %s lists the paths.
const AskScopeHintFmt = "allowed_paths is only a hint in this project, so fanin opened no question for: %s; change each " +
	"file the task needs and go on, the push is not refused for it"

// AskPath is the daemon route that asks the owner a run's question and waits for the answer.
func AskPath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/ask" }

// AskOption is one answer the owner can pick.
type AskOption struct {
	Label       string `json:"label" jsonschema:"the short answer, distinct from the other labels"`
	Description string `json:"description,omitempty" jsonschema:"one line on what this option means or costs"`
}

// Ask is the input of fanin_ask: one question to the owner.
type Ask struct {
	Question    string      `json:"question" jsonschema:"the decision the owner makes, with the context needed to make it"`
	Options     []AskOption `json:"options" jsonschema:"2 to 4 answers the owner can pick"`
	Recommended int         `json:"recommended" jsonschema:"the number of the recommended option, counted from 1"`
	Class       string      `json:"class,omitempty" jsonschema:"the owner-only class of this question; leave it out for any other question and use fanin_decide"`
	AllowText   bool        `json:"allow_text,omitempty" jsonschema:"true lets the owner answer in free text instead of picking an option"`
	WidenPaths  []string    `json:"widen_paths,omitempty" jsonschema:"scope question: the globs to add to allowed_paths; needs an option labelled Widen allowed_paths, which applies them"`
}

// AskAnswer is fanind's answer to an ask call.
type AskAnswer struct {
	QuestionID string `json:"question_id"`
	// Answer is the picked label, the owner's free text, or why fanin closed the question.
	Answer string `json:"answer"`
	// Option is the picked option counted from 1; 0 for free text or a close by fanin.
	Option int `json:"option,omitempty"`
	// Owner is true when the owner answered, false when fanind picked or fanin closed the question.
	Owner bool `json:"owner,omitempty"`
	// PickedByFanind is true when fanind answered with an option itself; an older daemon never sets it.
	PickedByFanind bool `json:"picked_by_fanind,omitempty"`
	// Widened lists the paths, comma-separated, that allowed_paths covers after fanind picked the widening.
	Widened string `json:"widened,omitempty"`
	// Routine is true when fanin opened no question (routine, or a scope question with nothing left to widen); Answer tells the worker what to do.
	Routine bool `json:"routine,omitempty"`
}

// Text renders the answer for the worker.
func (a AskAnswer) Text() string {
	switch {
	case a.Routine:
		return a.Answer
	case a.PickedByFanind:
		s := fmt.Sprintf("fanind picked option %d: %s", a.Option, a.Answer)
		if a.Widened != "" {
			s += "; allowed_paths now covers: " + a.Widened
		}
		return s
	case !a.Owner:
		return fmt.Sprintf("fanin closed the question without an owner answer: %s; %s", a.Answer, askClosedHint)
	case a.Option > 0:
		return fmt.Sprintf("the owner picked option %d: %s; %s", a.Option, a.Answer, SpecHint)
	default:
		return "the owner answered: " + a.Answer + "; " + SpecHint
	}
}
