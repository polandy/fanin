package model

import "time"

// UsageWindow is one window of a live usage reading: how much of it is used and when it resets.
type UsageWindow struct {
	Name     string
	UsedPct  float64
	ResetsAt time.Time
	Model    string
}

// UsageReading is the scheduler's last usage reading of one worker kind (SCENARIOS SF-58); Unknown when the
// command gave none, and then Windows is empty.
type UsageReading struct {
	Kind    string
	At      time.Time
	Unknown bool
	Windows []UsageWindow
}
