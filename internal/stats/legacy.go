package stats

import (
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// legacyNudgeKinds maps the detail of a worker_nudged event written before attrs (the template name or the
// fixed detail) to its kind.
var legacyNudgeKinds = map[string]model.NudgeKind{
	"nudge-continue": model.NudgeKindContinue, "nudge-secure": model.NudgeKindSecure,
	"nudge-secure-pr": model.NudgeKindSecure, "nudge-secured": model.NudgeKindSecure,
	"nudge-stall": model.NudgeKindStall, "nudge-regate": model.NudgeKindRegate,
	"nudge-ci-fixed": model.NudgeKindCIFixed, "nudge-fix": model.NudgeKindFix,
	"nudge-review": model.NudgeKindReview, "nudge-conflict": model.NudgeKindConflict,
	"nudge-pushed": model.NudgeKindPushed, "nudge-late": model.NudgeKindLate,
	"nudge-verify-red": model.NudgeKindVerifyRed, "nudge-clash": model.NudgeKindClash, "compact": model.NudgeKindCompact,
	"diagnosis": model.NudgeKindDiagnosis,
}

// deadlockPrefix leads the text of the owner question about a deadlocked project, which only asks for an
// acknowledgement.
const deadlockPrefix = "Project "

const deadlockMarker = " is deadlocked:"

// legacyNudgeKind is the kind of a nudge event without attrs; KindUnknown when its detail is not a known one.
func legacyNudgeKind(ev model.Event) string {
	if k, ok := legacyNudgeKinds[ev.Detail]; ok {
		return string(k)
	}
	return KindUnknown
}

// legacyQuestionClass is the class of a question event without attrs: the deadlock question is an artefact, any
// other is taken as real.
func legacyQuestionClass(ev model.Event) model.QuestionClass {
	if strings.HasPrefix(ev.Detail, deadlockPrefix) && strings.Contains(ev.Detail, deadlockMarker) {
		return model.QuestionArtefact
	}
	return model.QuestionReal
}

// legacyReview is the verdict of a review end event written before review_result; ok is false when its detail
// names none.
func legacyReview(ev model.Event) (v model.ReviewVerdict, ok bool) {
	switch ev.Type {
	case model.EventReviewFailed, model.EventReviewTimedOut:
		return model.ReviewFailed, true
	case model.EventReviewPosted:
		d := strings.ToLower(ev.Detail)
		switch {
		case strings.Contains(d, "not ready") || strings.Contains(d, "not_ready"):
			return model.ReviewNotReady, true
		case strings.Contains(d, "ready"):
			return model.ReviewReady, true
		}
	}
	return "", false
}
