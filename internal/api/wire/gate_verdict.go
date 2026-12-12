package wire

import "time"

// VerdictUnparsed is the state of a gate verdict whose stored detail could not be read; its summary is the raw
// detail.
const VerdictUnparsed = "unparsed"

// GateVerdict is a gate's structured answer for one PR head (SCENARIOS UI-11).
type GateVerdict struct {
	// Gate is the forge kind that read the PR, "none" when no reader did; empty for an old verdict line.
	Gate string `json:"gate"`
	// State is green, pending, red or VerdictUnparsed.
	State string `json:"state"`
	// Ready is set when the PR waits for the owner's go.
	Ready   bool   `json:"ready"`
	PR      int    `json:"pr"`
	Head    string `json:"head,omitempty"`
	Summary string `json:"summary"`
	// Reason is the gate reason of a red verdict, empty for an older one.
	Reason string `json:"reason,omitempty"`
	// Reviewer is the review context that passed, empty when the gate names none.
	Reviewer string    `json:"reviewer,omitempty"`
	At       time.Time `json:"at"`
}
