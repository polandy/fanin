package model

// NudgeKind is the kind of a worker_nudged event.
type NudgeKind string

// The nudge kinds.
const (
	NudgeKindFix       NudgeKind = "fix"
	NudgeKindReview    NudgeKind = "review"
	NudgeKindStall     NudgeKind = "stall"
	NudgeKindContinue  NudgeKind = "continue"
	NudgeKindVerifyRed NudgeKind = "verify_red"
	NudgeKindConflict  NudgeKind = "conflict"
	NudgeKindSecure    NudgeKind = "secure"
	NudgeKindRegate    NudgeKind = "regate"
	NudgeKindCIFixed   NudgeKind = "ci_fixed"
	NudgeKindPushed    NudgeKind = "pushed"
	NudgeKindLate      NudgeKind = "late"
	NudgeKindCompact   NudgeKind = "compact"
	NudgeKindDiagnosis NudgeKind = "diagnosis"
	NudgeKindClash     NudgeKind = "clash"
	NudgeKindScope     NudgeKind = "scope"
	NudgeKindVerify    NudgeKind = "verify"
	NudgeKindEffort    NudgeKind = "effort"
	// NudgeKindQuota resumes a run the model's usage limit held (SCENARIOS GH-67).
	NudgeKindQuota     NudgeKind = "quota"
	NudgeKindHeadMoved NudgeKind = "head_moved"
)
