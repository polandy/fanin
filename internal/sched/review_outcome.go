package sched

import "github.com/polandy/fanin/internal/model"

// ReviewOutcome is a posted review: the head it reviewed, its verdict and the findings of its comment.
type ReviewOutcome struct {
	Head     string
	Verdict  model.ReviewVerdict
	Findings []model.Finding
	// Blockers are the blockers of the comment's block; nil when it carried none.
	Blockers []model.Blocker
	// Description is the review.Fingerprint of the PR title and body the review saw.
	Description string
	// Facts are the verdicts fanind computed for the review and stated as facts (SCENARIOS OC-63).
	Facts []model.Fact
	// Reading is what the review read; the zero value records nothing.
	Reading ReviewReading
}

// ReviewReading is what a posted review read, recorded with its review_result (SCENARIOS OC-88).
type ReviewReading struct {
	Kind model.ReviewKind `json:"kind,omitempty"`
	// Earlier is the head a fix-diff, new-part or carried review built on.
	Earlier string `json:"earlier,omitempty"`
	// Decisions is the key of the PR's decisions the review saw.
	Decisions string `json:"decisions,omitempty"`
	// Fallback says why a review after a ready one read the whole PR.
	Fallback string `json:"fallback,omitempty"`
}

// attrs adds the reading's set fields to a.
func (r ReviewReading) attrs(a model.Attrs) {
	for k, v := range map[string]string{model.AttrReviewKind: string(r.Kind), model.AttrEarlierHead: r.Earlier,
		model.AttrDecisionsKey: r.Decisions, model.AttrFallback: r.Fallback} {
		if v != "" {
			a[k] = v
		}
	}
}
