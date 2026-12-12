package wire

import "time"

// The SSE event names of the live view, GET /api/v1/tasks/{id}/live; they are no event log types and are never stored.
const (
	// LiveScreenEvent carries a LiveScreen: the worker's screen changed or the viewer count did.
	LiveScreenEvent = "screen"
	// LiveEndedEvent carries a LiveEnd: the run ended and the stream closes.
	LiveEndedEvent = "ended"
	// LiveErrorEvent carries an Error: the screen could not be read and the stream closes.
	LiveErrorEvent = "error"
)

// LiveScreen is one frame of the live view: the newest screen of the run as plain text (escapes stripped).
type LiveScreen struct {
	RunID string    `json:"run_id"`
	Text  string    `json:"text"`
	At    time.Time `json:"at"`
	// Viewers is how many live views are open in fanind, this one included.
	Viewers int `json:"viewers"`
	// Truncated says older lines were cut to the byte cap.
	Truncated bool `json:"truncated,omitempty"`
}

// LiveEnd closes the live view of a run that ended.
type LiveEnd struct {
	RunID string `json:"run_id"`
	State string `json:"state"`
}
