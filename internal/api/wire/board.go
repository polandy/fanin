package wire

import "time"

// BoardTask is a task as the board lists it.
type BoardTask struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	Shape     string    `json:"shape"`
	UpdatedAt time.Time `json:"updated_at"`
	// Blocked is set on a queued task with a dependency that is still open, or one behind its project's open PR.
	Blocked bool `json:"blocked,omitempty"`
	// QuestionID names the open owner question of a task that waits for the owner.
	QuestionID string `json:"question_id,omitempty"`
	// Reason says why a waiting task without a question stopped (its last state detail or its dead wait), or why a
	// queued task waits behind its project's open PR (SCENARIOS CH-8).
	Reason string `json:"reason,omitempty"`
	// ReasonClass says who clears a queued task's wait: "self" (an event inside fanin) or "owner" (SCENARIOS WD-14).
	ReasonClass string `json:"reason_class,omitempty"`
	// WaitKind is set on a blocked task: "planned" (ends by itself) or "stuck" (nothing drives it) (SCENARIOS BR-9, BR-10).
	WaitKind string `json:"wait_kind,omitempty"`
	// WaitOn names the PR or task a blocked task waits behind, such as "PR #7 of a1", "a6" or "failed a13".
	WaitOn string `json:"wait_on,omitempty"`
	// Priority is set on a high task only (SCENARIOS CH-6).
	Priority string `json:"priority,omitempty"`
	// FixLane is set on a task of the fix lane, such as an expedited one (SCENARIOS CH-8, OA-32).
	FixLane bool `json:"fix_lane,omitempty"`
}

// BoardDone is the Erledigt section: the tasks done in the project's current batch.
type BoardDone struct {
	Count  int         `json:"count"`
	Newest []BoardTask `json:"newest"`
}

// BoardReady is a PR that passed the gate and waits for the owner's go.
type BoardReady struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	PR    int    `json:"pr"`
	// Verdict is the gate's verdict line, such as "GREEN fix it; changes code".
	Verdict   string    `json:"verdict"`
	UpdatedAt time.Time `json:"updated_at"`
	// GateVerdict is the structured verdict the entry is ready by (SCENARIOS UI-11).
	GateVerdict GateVerdict `json:"gate_verdict"`
	// PRURL links the PR on its forge; empty when the forge has no base URL.
	PRURL string `json:"pr_url,omitempty"`
}

// BoardProject is the board of one project (SCENARIOS ST-2).
type BoardProject struct {
	Project string `json:"project"`
	// Done counts the tasks done since the oldest task that is still open was created, and lists the newest few.
	Done BoardDone `json:"done"`
	// Next are the queued tasks that have not started.
	Next []BoardTask `json:"next"`
	// Waiting are the tasks that wait on the owner: needs_owner, paused or failed, and a gating one whose next step is
	// the owner's but not a plain go (SCENARIOS BR-21).
	Waiting []BoardTask `json:"waiting"`
	// Ready are the gating tasks whose current gate verdict is ready for a go the owner still owes (SCENARIOS BR-21).
	Ready []BoardReady `json:"ready"`
	// Holds are the project's active CI and merge holds; each can be lifted.
	Holds []Hold `json:"holds"`
	// Decisions are the open decision-shaped tasks that are not already in Waiting.
	Decisions []BoardTask `json:"decisions"`
	// Running are the running tasks that are not decisions, each with its latest run (SCENARIOS UI-7).
	Running []BoardRun `json:"running"`
	// Gating are the gating and post_merge tasks with their PR and gate stage; Ready is a subset (SCENARIOS UI-7).
	Gating []BoardGate `json:"gating"`
	// Failed counts the failed tasks and lists the newest few with their reason (SCENARIOS UI-8).
	Failed BoardFailed `json:"failed"`
	// Queue are the next few queued tasks in dispatch order (SCENARIOS CH-42).
	Queue []QueueTask `json:"queue"`
	// Backlog are the ideas that wait for a promote; the scheduler never picks them and they carry no reason
	// (SCENARIOS CH-16).
	Backlog []BoardTask `json:"backlog"`
	// Verify is the project's verify summary; nil without verify_run.
	Verify *BoardVerify `json:"verify,omitempty"`
	// IntakeWarned counts the queued and backlog tasks that carry intake warnings (SCENARIOS IN-18).
	IntakeWarned int `json:"intake_warned,omitempty"`
}

// QueueTask is a queued task at its place in the project's dispatch order (SCENARIOS CH-42).
type QueueTask struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Priority string `json:"priority"`
	// Position counts from 1 across the project's queued tasks.
	Position int   `json:"position"`
	Rank     int64 `json:"rank"`
	// Reason says why the task cannot start yet; empty when it can.
	Reason string `json:"reason,omitempty"`
}

// BoardRun is a running task with its latest run; the run fields are empty while no run exists.
type BoardRun struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Shape     string    `json:"shape"`
	UpdatedAt time.Time `json:"updated_at"`
	// Priority is set on a high task only (SCENARIOS CH-6).
	Priority string `json:"priority,omitempty"`
	// FixLane is set on a task of the fix lane, such as an expedited one (SCENARIOS CH-8, OA-32).
	FixLane bool `json:"fix_lane,omitempty"`
	// PR is the PR the task continues; 0 when it has none.
	PR        int       `json:"pr,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	Slot      int       `json:"slot,omitempty"`
	Host      string    `json:"host,omitempty"`
	StartedAt time.Time `json:"started_at,omitzero"`
}

// The gate stages of a BoardGate.
const (
	// GateStageChecking is a gate without a verdict, or one that neither waits on the go nor merges.
	GateStageChecking = "checking"
	// GateStageReady is a PR whose latest verdict waits on the owner's go.
	GateStageReady = "ready"
	// GateStageMerging is a PR that merges: a green verdict, an owner go after the verdict, or post_merge.
	GateStageMerging = "merging"
)

// BoardGate is a gating or post_merge task with its PR and gate stage.
type BoardGate struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	Shape     string    `json:"shape"`
	UpdatedAt time.Time `json:"updated_at"`
	// Priority is set on a high task only (SCENARIOS CH-6).
	Priority string `json:"priority,omitempty"`
	// PR is from the latest verdict, else the task, else the latest run's result; 0 when none names one.
	PR    int    `json:"pr,omitempty"`
	Stage string `json:"stage"`
	// Verdict is the latest gate verdict as its verdict line, or its stored detail when unparsed; empty before the first.
	Verdict string `json:"verdict,omitempty"`
	// GateVerdict is the latest structured verdict (SCENARIOS UI-11); nil before the first.
	GateVerdict *GateVerdict `json:"gate_verdict,omitempty"`
	// PRURL links the PR on its forge; empty when the forge has no base URL or no verdict names the PR.
	PRURL string `json:"pr_url,omitempty"`
}

// BoardFailed is the failed list: every failed task of the project counted, the newest few listed.
type BoardFailed struct {
	Count  int         `json:"count"`
	Newest []BoardTask `json:"newest"`
}
