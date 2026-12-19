package wire

// QueueView is the answer of GET /api/v1/queue: each project's queued tasks as the scheduler's picker orders them.
type QueueView struct {
	Projects []ProjectQueue `json:"projects"`
}

// ProjectQueue is one project's queue (SCENARIOS CH-47). Entries list the ready tasks in pick order, then the tasks
// that wait on an after.
type ProjectQueue struct {
	Project string `json:"project"`
	Paused  bool   `json:"paused"`
	// Slots of MaxParallel are in use.
	Slots       int          `json:"slots"`
	MaxParallel int          `json:"max_parallel"`
	Entries     []QueueEntry `json:"entries"`
}

// QueueEntry is one queued task and why it waits.
type QueueEntry struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Priority string `json:"priority"`
	Rank     int64  `json:"rank"`
	FixLane  bool   `json:"fix_lane,omitempty"`
	// Lane is the task's lane in a serial_parallel lanes project; empty elsewhere (SCENARIOS CH-64).
	Lane string `json:"lane,omitempty"`
	// Position counts from 1 in the order the picker tries the ready tasks; 0 for a task that waits on an after.
	Position int `json:"position"`
	// Overlap is true when the task's allowed paths overlap an active PR and the picker ranks it behind the others.
	Overlap bool `json:"overlap,omitempty"`
	// After lists the task's waits.
	After []string `json:"after,omitempty"`
	// Wait says why the task does not start; nil when nothing holds it back.
	Wait *QueueWait `json:"wait,omitempty"`
}

// QueueWait is a queued task's wait: its model.WaitKind, the task it waits behind and the lines for a row and a detail.
type QueueWait struct {
	Kind  string `json:"kind"`
	Class string `json:"class"`
	// BlockedBy is the task a chain waits for; empty for the other kinds.
	BlockedBy string `json:"blocked_by,omitempty"`
	Short     string `json:"short"`
	Text      string `json:"text"`
}
