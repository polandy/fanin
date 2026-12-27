package sched

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/lesson"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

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

// appendReviewResult appends the review_result event of res in tx, when res has a verdict; its detail is res.note,
// else detail.
func appendReviewResult(ctx context.Context, tx *store.Tx, p config.Project, run model.Run, round int, detail string,
	res reviewResult) error {
	if res.verdict == "" {
		return nil
	}
	attrs := model.Attrs{model.AttrVerdict: string(res.verdict), model.AttrRound: strconv.Itoa(round),
		model.AttrHead: res.head}
	if res.facts != nil {
		attrs[model.AttrFailedFacts] = model.JoinFacts(model.FailedFacts(res.facts))
	}
	res.reading.attrs(attrs)
	resultDetail := detail
	if res.note != "" {
		resultDetail = res.note
	}
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewResult, Project: p.Name,
		TaskID: run.TaskID, RunID: run.ID, Detail: resultDetail, Attrs: attrs})
	return err
}

// recordFindings records the lessons of findings, when the project has a quality ladder, and appends each as a
// review_finding event in tx.
func recordFindings(ctx context.Context, tx *store.Tx, p config.Project, run model.Run, findings []model.Finding) error {
	if p.Quality != nil {
		hits := make([]model.LessonHit, 0, len(findings))
		for _, f := range findings {
			hits = append(hits, model.LessonHit{Rule: f.Rule, Text: f.Lesson, Layer: f.Layer,
				Source: model.LessonSourceReview + string(run.TaskID)})
		}
		if err := lesson.Record(ctx, tx, p.Name, *p.Quality, p.Lessons.Window.Std(), hits); err != nil {
			return err
		}
	}
	for _, f := range findings {
		d, err := json.Marshal(f)
		if err != nil {
			return fmt.Errorf("encode finding %q: %w", f.Rule, err)
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewFinding, Project: p.Name,
			TaskID: run.TaskID, RunID: run.ID, Detail: string(d)}); err != nil {
			return err
		}
	}
	return nil
}

// The log lines of follow-up blockers that queue no task (SCENARIOS OC-28).
const (
	// FollowUpNoImpactLog counts the follow-ups without a valid impact.
	FollowUpNoImpactLog = "sched: follow-ups without an impact queue no task"
	// FollowUpDuplicateLog counts the follow-ups whose title an open task of the project has.
	FollowUpDuplicateLog = "sched: follow-ups an open task already covers queue no task"
)

// logFollowUps logs the follow-up blockers of PR pr that queued no task.
func logFollowUps(ctx context.Context, log *slog.Logger, pr int, f store.FollowUpTasks) {
	if n := len(f.NoImpact); n > 0 {
		log.InfoContext(ctx, FollowUpNoImpactLog, "pr", pr, "count", n, "blockers", f.NoImpact)
	}
	if n := len(f.Duplicate); n > 0 {
		log.InfoContext(ctx, FollowUpDuplicateLog, "pr", pr, "count", n, "blockers", f.Duplicate)
	}
}

// saveReviewRound saves the blockers and the seen description of res's round in tx, or only the seen description
// of res's PR without a round; it returns what became of the round's follow-ups.
func saveReviewRound(ctx context.Context, tx *store.Tx, p config.Project, run model.Run,
	res reviewResult) (store.FollowUpTasks, error) {
	var followUps store.FollowUpTasks
	if res.round != nil {
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil {
			return followUps, err
		}
		if followUps, err = tx.SaveBlockers(ctx, task, res.round.pr, res.round.out.Ledger,
			res.round.out.FollowUps, res.round.out.Progress); err != nil {
			return followUps, err
		}
		if err := tx.SaveDescriptionSeen(ctx, run.TaskID, p.Name, res.round.pr, res.round.desc); err != nil {
			return followUps, err
		}
	}
	if res.round == nil && res.pr != 0 {
		if err := tx.SaveDescriptionSeen(ctx, run.TaskID, p.Name, res.pr, res.desc); err != nil {
			return followUps, err
		}
	}
	return followUps, nil
}
