package faninmcp

import (
	"net/url"
	"strings"
)

// NonRoutineClasses are the questions a worker never decides itself: it asks the owner with fanin_ask. The worker
// prompt and the validation of fanin_decide both read this list.
var NonRoutineClasses = []string{
	"the change would leave the task's stated scope, or contradict its spec or an earlier owner decision",
	"a wrong decision needs costly rework",
	"it touches secrets, credentials, deletion of data, a release or a deploy",
	"it changes a public API, schema or stored format incompatibly",
	"you have no clear recommendation",
}

// NonRoutineText renders NonRoutineClasses as one sentence part.
func NonRoutineText() string { return strings.Join(NonRoutineClasses, "; ") }

// DecideRefusalHint tells the worker what to do with a question fanin_decide refuses.
const DecideRefusalHint = "ask the owner with fanin_ask instead"

// DecidePath is the daemon route that records a run's decision.
func DecidePath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/decide" }

// Decide is the input of fanin_decide: a routine question the worker decided with its own recommendation.
type Decide struct {
	Question string      `json:"question" jsonschema:"the routine question, with the context the owner needs to review it"`
	Options  []AskOption `json:"options" jsonschema:"2 to 4 answers you considered"`
	Chosen   int         `json:"chosen" jsonschema:"the number of the option you took, counted from 1"`
	Why      string      `json:"why" jsonschema:"one line on why you took it"`
	Routine  bool        `json:"routine" jsonschema:"true confirms that none of the non-routine classes applies; otherwise use fanin_ask"`
}

// DecideAnswer is fanind's answer to a decide call.
type DecideAnswer struct {
	DecisionID string `json:"decision_id"`
}

// Text renders the answer for the worker.
func (a DecideAnswer) Text() string {
	return "decision " + a.DecisionID + " recorded for the owner's review; go on with your chosen option, do not wait"
}
