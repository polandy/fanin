package model

import "time"

// GuardVerdict is the result of the second guard check on one head (SCENARIOS QL-51 to QL-53).
type GuardVerdict string

// The verdicts of a guard check; only GuardClear ever spares the owner's go.
const (
	// GuardClear is a check that judged every guarded file as loosening nothing.
	GuardClear GuardVerdict = "clear"
	// GuardLoosens is a check that found a loosening.
	GuardLoosens GuardVerdict = "loosens"
	// GuardUnsure is a check in doubt, or a diff no model is asked about.
	GuardUnsure GuardVerdict = "unsure"
	// GuardFailed is a check without a readable answer.
	GuardFailed GuardVerdict = "failed"
)

// AllGuardVerdicts lists every GuardVerdict.
var AllGuardVerdicts = []GuardVerdict{GuardClear, GuardLoosens, GuardUnsure, GuardFailed}

// GuardAnswer is the checker's answer for one file: does the change loosen anything.
type GuardAnswer string

// The answers for a file.
const (
	GuardAnswerNo     GuardAnswer = "no"
	GuardAnswerYes    GuardAnswer = "yes"
	GuardAnswerUnsure GuardAnswer = "unsure"
)

// AllGuardAnswers lists every GuardAnswer.
var AllGuardAnswers = []GuardAnswer{GuardAnswerNo, GuardAnswerYes, GuardAnswerUnsure}

// GuardFile is the checker's answer for one guarded file.
type GuardFile struct {
	Path    string      `json:"path"`
	Loosens GuardAnswer `json:"loosens"`
	Why     string      `json:"why"`
}

// GuardCheck is one guard check of a PR, bound to the exact head it judged.
type GuardCheck struct {
	Project string
	TaskID  TaskID
	PR      int
	Head    string
	Base    string
	Verdict GuardVerdict
	// Reason is the checker's summary, or why no model was asked or no answer was readable.
	Reason string
	// Files are the answers per guarded file; empty without a readable answer.
	Files []GuardFile
	Model string
	// CarriedFrom is the checked head this verdict was carried over from; empty for a check of its own.
	CarriedFrom string
	At          time.Time
}
