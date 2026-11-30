package model

import "time"

// SuspectTest is one report of a test that a worker found red for a cause outside its diff (see SCENARIOS BR-2).
type SuspectTest struct {
	Project string
	// Test is the test's SuspectKey.
	Test   string
	TaskID TaskID
	RunID  RunID
	// FixTask is the fix task this report queued, or empty.
	FixTask TaskID
	At      time.Time
}
