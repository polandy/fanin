package model

import "time"

// LabelLearn marks a learn task: the task fanind queues for a recurring red cause (SCENARIOS LR-1).
const LabelLearn = "learn"

// ReasonLearned is a learn task's PR whose body lacks its Learned section or trailer (SCENARIOS LR-8).
const ReasonLearned GateReason = "learned_section"

// TrailerLearnedCause is the squash commit trailer that names the red cause a learn PR prevents (SCENARIOS LR-8).
const TrailerLearnedCause = "Learned-Cause"

// LearnTask is the learn row of one learn task: what queued it and when its PR merged (SCENARIOS LR-1, LR-5).
type LearnTask struct {
	TaskID  TaskID
	Project string
	Cause   RedCause
	// Count is the number of red verdicts of Cause that queued the task.
	Count int
	// Threshold and Window are the learn.threshold and lessons.window that queued it; Window also bounds After.
	Threshold int
	Window    time.Duration
	// Dropped counts the evidence excerpts left out because they still looked like a secret after redaction.
	Dropped   int
	CreatedAt time.Time
	// MergeCommit is the merged head of the task's PR; empty until it merged.
	MergeCommit string
	// MergedAt is when the PR merged; zero until then.
	MergedAt time.Time
}

// Merged reports whether the learn task's PR merged.
func (l LearnTask) Merged() bool { return !l.MergedAt.IsZero() }

// LearnRow is a learn task as the stats list it: its row, its task's state and PR, and the reds of its cause since
// the merge (SCENARIOS LR-9).
type LearnRow struct {
	LearnTask
	State TaskState
	PR    int
	// After counts the red verdicts of Cause since the merge, at most one window; nil before the merge.
	After *int
}

// RedEvidence is one red gate verdict as a learn task quotes it: its task, PR and the cause and summary text.
type RedEvidence struct {
	TaskID TaskID
	PR     int
	Text   string
	At     time.Time
}
