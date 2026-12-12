package wire

// HeartbeatType is the SSE event an idle stream sends; its data line is empty (SCENARIOS AC-19).
const HeartbeatType = "heartbeat"

// Stream describes the event stream: the heartbeat, every event type it sends, and those that change the snapshot.
type Stream struct {
	// HeartbeatMS is how often an idle stream sends HeartbeatEvent.
	HeartbeatMS    int64  `json:"heartbeat_ms"`
	HeartbeatEvent string `json:"heartbeat_event"`
	// EventTypes are every event type the stream names; RefreshTypes those after which the snapshot reads differently.
	EventTypes   []string `json:"event_types"`
	RefreshTypes []string `json:"refresh_types"`
}
