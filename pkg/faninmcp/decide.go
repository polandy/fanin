package faninmcp

import (
	"net/url"
	"strings"
)

// Keys of the owner-only question classes; fanin_ask names one in its class argument.
const (
	ClassSecret       = "secret"
	ClassDelete       = "delete"
	ClassRelease      = "release"
	ClassDeploy       = "deploy"
	ClassIrreversible = "irreversible"
)

// NonRoutineClass is a question only the owner answers.
type NonRoutineClass struct {
	Key  string
	Text string
}

// NonRoutineClasses are the questions a worker never decides itself: it asks the owner with fanin_ask. Every other
// question it decides and records with fanin_decide. The worker prompts, fanin_ask and fanin_decide read this list.
var NonRoutineClasses = []NonRoutineClass{
	{ClassSecret, "it needs a secret or credential"},
	{ClassDelete, "it deletes data"},
	{ClassRelease, "it is a release"},
	{ClassDeploy, "it is a prod deploy"},
	{ClassIrreversible, "it is an irreversible step outside your worktree"},
}

// NonRoutineText renders NonRoutineClasses as one sentence part.
func NonRoutineText() string {
	texts := make([]string, 0, len(NonRoutineClasses))
	for _, c := range NonRoutineClasses {
		texts = append(texts, c.Text)
	}
	return strings.Join(texts, "; ")
}

// NonRoutineKeys renders the class keys for a tool description.
func NonRoutineKeys() string {
	keys := make([]string, 0, len(NonRoutineClasses))
	for _, c := range NonRoutineClasses {
		keys = append(keys, c.Key)
	}
	return strings.Join(keys, ", ")
}

// IsNonRoutine reports whether key names an owner-only class.
func IsNonRoutine(key string) bool {
	for _, c := range NonRoutineClasses {
		if c.Key == key {
			return true
		}
	}
	return false
}

// DecideRefusalHint tells the worker what to do with a question fanin_decide refuses.
const DecideRefusalHint = "ask the owner with fanin_ask instead"

// DecisionSpecRule tells the worker where a decision it took belongs (SCENARIOS OA-64).
const DecisionSpecRule = "write the chosen behaviour into the spec or concept document of the affected feature in this " +
	"PR, as normal spec text, and name the decision under ## Decisions (self) in the PR description with a link to " +
	"that spec section, or with \"no spec impact: <reason>\" when it changes nothing a spec states"

// DecidePath is the daemon route that records a run's decision.
func DecidePath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/decide" }

// Decide is the input of fanin_decide: a routine question the worker decided with its own recommendation.
type Decide struct {
	Question  string      `json:"question" jsonschema:"the routine question, with the context the owner needs to review it"`
	Options   []AskOption `json:"options" jsonschema:"2 to 4 answers you considered"`
	Chosen    int         `json:"chosen" jsonschema:"the number of the option you took, counted from 1"`
	Why       string      `json:"why" jsonschema:"one line on why you took it"`
	Routine   bool        `json:"routine" jsonschema:"true confirms that none of the owner-only classes applies; otherwise use fanin_ask"`
	Important bool        `json:"important,omitempty" jsonschema:"true flags a decision the owner should review first: scope, a spec contradiction, costly rework, an incompatible API or schema change, or no clear recommendation"`
}

// DecideAnswer is fanind's answer to a decide call.
type DecideAnswer struct {
	DecisionID string `json:"decision_id"`
}

// Text renders the answer for the worker.
func (a DecideAnswer) Text() string {
	return "decision " + a.DecisionID + " recorded; the merge of this PR confirms it; go on with your chosen option, do not " +
		"wait; " + DecisionSpecRule
}
