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
}
