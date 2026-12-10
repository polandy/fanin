package model

import (
	"strings"
)

// legacyNudgeKinds maps the detail of a worker_nudged event written before attrs (the template name or the
// fixed detail) to its kind.
var legacyNudgeKinds = map[string]NudgeKind{
	"nudge-continue": NudgeKindContinue, "nudge-secure": NudgeKindSecure,
	"nudge-secure-pr": NudgeKindSecure, "nudge-secured": NudgeKindSecure,
	"nudge-stall": NudgeKindStall, "nudge-regate": NudgeKindRegate,
	"nudge-ci-fixed": NudgeKindCIFixed, "nudge-fix": NudgeKindFix,
	"nudge-review": NudgeKindReview, "nudge-conflict": NudgeKindConflict,
	"nudge-pushed": NudgeKindPushed, "nudge-late": NudgeKindLate,
	"nudge-verify-red": NudgeKindVerifyRed, "nudge-clash": NudgeKindClash, "compact": NudgeKindCompact,
	"diagnosis": NudgeKindDiagnosis,
}

// deadlockPrefix leads the text of the owner question about a deadlocked project, which only asks for an
// acknowledgement.
const deadlockPrefix = "Project "

const deadlockMarker = " is deadlocked:"

// legacyNudgeKind is the kind of a nudge event without attrs; KindUnknown when its detail is not a known one.
func legacyNudgeKind(ev Event) string {
	if k, ok := legacyNudgeKinds[ev.Detail]; ok {
		return string(k)
	}
	return KindUnknown
}

// legacyQuestionClass is the class of a question event without attrs: the deadlock question is an artefact, any
// other is taken as real.
func legacyQuestionClass(ev Event) QuestionClass {
	if strings.HasPrefix(ev.Detail, deadlockPrefix) && strings.Contains(ev.Detail, deadlockMarker) {
		return QuestionArtefact
	}
	return QuestionReal
}

// legacyReview is the verdict of a review end event written before review_result; ok is false when its detail
// names none.
func legacyReview(ev Event) (v ReviewVerdict, ok bool) {
	switch ev.Type {
	case EventReviewFailed, EventReviewTimedOut:
		return ReviewFailed, true
	case EventReviewPosted:
		d := strings.ToLower(ev.Detail)
		switch {
		case strings.Contains(d, "not ready") || strings.Contains(d, "not_ready"):
			return ReviewNotReady, true
		case strings.Contains(d, "ready"):
			return ReviewReady, true
		}
	}
	return "", false
}
