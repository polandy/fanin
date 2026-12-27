package model

import (
	"slices"
	"strings"
	"time"
)

// LabelLearn marks a learn task: the task fanind queues for a recurring red cause (SCENARIOS LR-1).
const LabelLearn = "learn"

// StandingPriority is what t's priority weighs outside the queue order: a learn task's high counts as normal.
func (t Task) StandingPriority() Priority {
	if t.Priority == PriorityHigh && slices.Contains(t.Labels, LabelLearn) {
		return PriorityNormal
	}
	return t.Priority
}

// HighPassesLimits is true for a high task that may pass the start limits.
func (t Task) HighPassesLimits() bool {
	return t.StandingPriority() == PriorityHigh
}

// ReasonLearned is a learn task's PR whose body lacks its Learned section or trailer (SCENARIOS LR-8).
const ReasonLearned GateReason = "learned_section"

// ReasonLearnModifiesCode is a learn PR that edits, renames or deletes a file that is not Markdown (SCENARIOS LR-24).
const ReasonLearnModifiesCode GateReason = "learn_modifies_code"

// TrailerLearnedCause is the squash commit trailer that names the red cause a learn PR prevents (SCENARIOS LR-8).
const TrailerLearnedCause = "Learned-Cause"

// LearnVerdict is what the evaluation of a merged learn fix found (SCENARIOS LR-11).
type LearnVerdict string

// The learn verdicts; the empty verdict is a fix not evaluated yet.
const (
	VerdictEffective    LearnVerdict = "effective"
	VerdictIneffective  LearnVerdict = "ineffective"
	VerdictInconclusive LearnVerdict = "inconclusive"
)

// LearnKind says why a learn task exists.
type LearnKind string

// The kinds of learn task: the first fix of a recurring cause, the follow-up after an ineffective fix, the revert
// after an ineffective follow-up (SCENARIOS LR-12, LR-13) and the check task of a review rule (QL-42).
const (
	LearnFix      LearnKind = "fix"
	LearnFollowUp LearnKind = "follow_up"
	LearnRevert   LearnKind = "revert"
	LearnCheck    LearnKind = "check"
)

// ReviewRuleCausePrefix leads the cause of a check task's learn row (SCENARIOS QL-42).
const ReviewRuleCausePrefix = "review:"

// ReviewRuleCause is the learn-row cause of the review rule; no red trigger reads it.
func ReviewRuleCause(rule string) RedCause { return RedCause(ReviewRuleCausePrefix + rule) }

// ReviewRuleOf is the rule of a cause built by ReviewRuleCause; ok is false for any other cause.
func ReviewRuleOf(c RedCause) (string, bool) {
	rule, ok := strings.CutPrefix(string(c), ReviewRuleCausePrefix)
	return rule, ok && rule != ""
}

// RuleLeak is one finding of a review rule that a check did not stop: its task, PR and path (SCENARIOS QL-44).
type RuleLeak struct {
	TaskID TaskID
	PR     int
	Path   string
}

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
	// Kind is why the task exists; Parent is the learn task a follow-up or revert answers, empty for a fix.
	Kind   LearnKind
	Parent TaskID
	// Verdict is the evaluation's finding, empty before one; Evaluations counts the evaluations that found it
	// inconclusive so far and EvaluatedAt is when the last one ran (zero before).
	Verdict     LearnVerdict
	Evaluations int
	EvaluatedAt time.Time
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
