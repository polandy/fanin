package model

// The events of a cron entry's skipped dates (SCENARIOS IN-20, IN-21).
const (
	// EventSkippedPrecheck records on a project a cron date whose precheck exited non-zero or timed out; the detail
	// names the entry and the cause.
	EventSkippedPrecheck EventType = "skipped_precheck"
	// EventCronMissed records on a project a cron date older than its grace window when fanind found it; the detail
	// names the entry and the date.
	EventCronMissed EventType = "cron_missed"
)
