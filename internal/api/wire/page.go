package wire

// The page sizes of the history reads (AC-13, AC-14): the default limit, the most a limit may ask for, and the
// events a task read carries.
const (
	ListPageSize = 50
	ListPageMax  = 200
	DetailEvents = 50
)

// TaskEvents is the JSON answer of GET /api/v1/tasks/{id}/events: a page of the task's events, oldest first (AC-14).
type TaskEvents struct {
	Events []Event `json:"events"`
	// NextCursor continues after the last event of the page; empty on the last page.
	NextCursor string `json:"next_cursor,omitempty"`
	// Limit is the page size served, after clamping.
	Limit int `json:"limit"`
	// Notice says why the page size differs from the asked one.
	Notice string `json:"notice,omitempty"`
	// EventsPruned is how many events before this page the retention pass pruned (OB-39).
	EventsPruned int `json:"events_pruned,omitempty"`
}

// The page sizes of GET /api/v1/events/log (AC-29): the default limit and the most a limit may ask for.
const (
	EventLogSize = 100
	EventLogMax  = 1000
)

// Runs is the answer of GET /api/v1/tasks/{id}/runs: the task's runs by number, without report tokens (AC-24).
type Runs struct {
	Runs []Run `json:"runs"`
}

// EventLog is the answer of GET /api/v1/events/log: a page of the event log in seq order (AC-29).
type EventLog struct {
	Events []Event `json:"events"`
	// NextCursor is the seq to pass as after for the next page; empty on the last page.
	NextCursor string `json:"next_cursor,omitempty"`
	// Limit is the page size served, after clamping.
	Limit int `json:"limit"`
	// Notice says why the page size differs from the asked one.
	Notice string `json:"notice,omitempty"`
}
