package model

import (
	"encoding/json"
	"time"
)

// Size caps of a stored formal result; data over a cap is refused, never cut.
const (
	// FormalCounterexampleMax is the most bytes of counterexample JSON a result holds.
	FormalCounterexampleMax = 64 * 1024
	// FormalStateGraphMax is the most bytes of state graph JSON a result holds.
	FormalStateGraphMax = 256 * 1024
)

// The outcomes of a formal-verification result (docs/dev/spec/formal.md).
const (
	// FormalPass is a result where every property holds within its bounds.
	FormalPass = "pass"
	// FormalViolation is a result where the code breaks a property.
	FormalViolation = "violation"
	// FormalModelError is a result where the model is wrong or no longer checks.
	FormalModelError = "model_error"
	// FormalStale is a result where covered code changed after the sync commit.
	FormalStale = "stale"
	// FormalSkillBroken is a result where the skill itself failed.
	FormalSkillBroken = "skill_broken"
)

// FormalOutcomes lists every valid outcome.
var FormalOutcomes = []string{FormalPass, FormalViolation, FormalModelError, FormalStale, FormalSkillBroken}

// FormalResult is the outcome of one formal-verification run for one area.
type FormalResult struct {
	RunID   RunID
	Area    string
	Project string
	// Outcome is pass, violation, model_error, stale or skill_broken.
	Outcome     string
	Tool        string
	ToolVersion string
	Bounds      string
	// Counterexample is a JSON list of steps; empty means none.
	Counterexample json.RawMessage
	// StateGraph is the JSON graph of the checked states; empty means none.
	StateGraph json.RawMessage
	SyncCommit string
	HeadSHA    string
	// CheckedAt is set by the store from its clock.
	CheckedAt time.Time
}
