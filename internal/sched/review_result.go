package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ReviewResultUnreadable leads the review_failed detail of a review result file a restart cannot apply (RP-23).
const ReviewResultUnreadable = "review result file unreadable, the review runs again"

// reviewResultPerm is the mode of a review result file.
const reviewResultPerm = 0o600

// errMalformedReview matches a review result file that is not the verdict of the leased review.
var errMalformedReview = errors.New("sched: malformed review result file")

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
	// Held is set when the review did not finish and only a not ready answer stands: it is no round (SCENARIOS OC-85).
	Held bool
	// Reading is what the review read; the zero value records nothing.
	Reading ReviewReading
}

// reviewFile is the verdict a review leaves in its run directory before it reports to the loop (SCENARIOS RP-21).
type reviewFile struct {
	RunID    model.RunID         `json:"run_id"`
	PR       int                 `json:"pr"`
	Head     string              `json:"head"`
	Verdict  model.ReviewVerdict `json:"verdict"`
	Findings []model.Finding     `json:"findings,omitempty"`
	// Blockers keeps nil apart from empty: nil is a comment without a blocker block.
	Blockers    []model.Blocker `json:"blockers"`
	Description string          `json:"description,omitempty"`
	Held        bool            `json:"held,omitempty"`
	Reading     ReviewReading   `json:"reading,omitzero"`
}

// reviewResultPath is the result file of the review of head in run; "" without run files.
func (s *Scheduler) reviewResultPath(run model.Run, head string) string {
	if s.d.Files == nil {
		return ""
	}
	return filepath.Join(s.d.Files.RunDir(run.ID), "review-"+head+".json")
}

// writeReviewResult writes out to path; a failed write only warns, a restart then reruns the review.
func (s *Scheduler) writeReviewResult(ctx context.Context, p config.Project, path string, run model.Run, pr int, out ReviewOutcome) {
	if path == "" {
		return
	}
	data, err := json.Marshal(reviewFile{RunID: run.ID, PR: pr, Head: out.Head, Verdict: out.Verdict,
		Findings: out.Findings, Blockers: out.Blockers, Description: out.Description,
		Held: out.Held, Reading: out.Reading})
	if err == nil {
		err = atomicfile.Write(path, data, reviewResultPerm)
	}
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx,
			"sched: review result file not written; a restart before its verdict applies reviews again",
			"path", path, "err", err)
	}
}

// readReviewResult reads the result of the review of head in run, PR pr; a missing file matches os.ErrNotExist,
// one that is not this review's verdict errMalformedReview.
func readReviewResult(path string, run model.Run, pr int, head string) (ReviewOutcome, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ReviewOutcome{}, fmt.Errorf("read %s: %w", path, err)
	}
	var f reviewFile
	if err := json.Unmarshal(data, &f); err != nil {
		return ReviewOutcome{}, fmt.Errorf("%w: %s: %w", errMalformedReview, path, err)
	}
	if f.RunID != run.ID || f.PR != pr || f.Head != head ||
		(f.Verdict != model.ReviewReady && f.Verdict != model.ReviewNotReady) {
		return ReviewOutcome{}, fmt.Errorf("%w: %s holds run %q PR #%d head %q verdict %q, want run %q PR #%d head %q "+
			"and verdict %s or %s", errMalformedReview, path, f.RunID, f.PR, f.Head, f.Verdict, run.ID, pr, head,
			model.ReviewReady, model.ReviewNotReady)
	}
	return ReviewOutcome{Head: f.Head, Verdict: f.Verdict, Findings: f.Findings, Blockers: f.Blockers,
		Description: f.Description, Held: f.Held, Reading: f.Reading}, nil
}

// resumeReviews ends each review a stop cut off: its result applies once, as a live one would; with none or an
// unreadable one its worktree is cleared and it runs again on the same head (SCENARIOS RP-21 to RP-23). Then the
// fresh reviews of the start run (OC-65).
func (s *Scheduler) resumeReviews(ctx context.Context) error {
	cut := s.cutReviews
	s.cutReviews = nil
	for _, l := range cut {
		if err := s.resumeReview(ctx, l); err != nil {
			return fmt.Errorf("sched: resume the review of task %s: %w", l.TaskID, err)
		}
	}
	return s.recheckFresh(ctx)
}

// resumeReview ends the review lease l a stop cut off.
func (s *Scheduler) resumeReview(ctx context.Context, l store.Lease) error {
	p, ok := s.project(l.Project)
	if !ok {
		return nil
	}
	t, err := s.d.Store.Task(ctx, l.TaskID)
	if err != nil {
		return fmt.Errorf("read the task: %w", err)
	}
	if t.State != model.TaskGating {
		return nil
	}
	j, ok, err := s.lastPR(ctx, p, t)
	if err != nil || !ok {
		return err
	}
	log := s.logFor(p.Name, t.ID, j.run.ID)
	out, err := readReviewResult(l.Result, j.run, j.pr, l.Subject)
	switch {
	case err == nil:
		delete(s.reviewFails, t.ID)
		s.reviewed[t.ID] = out.Head
		log.InfoContext(ctx, ReviewPosted, "pr", j.pr, "head", out.Head, "from", l.Result)
		return s.reviewPosted(ctx, p, j.run, j.pr, out)
	case errors.Is(err, os.ErrNotExist):
		log.InfoContext(ctx, "sched: review cut off by a stop, it runs again", "pr", j.pr, "head", l.Subject)
		if err := s.clearReview(ctx, p, j.pr); err != nil {
			return err
		}
		return s.armRegate(ctx, p, t.ID, s.d.Clock.Now())
	}
	log.WarnContext(ctx, ReviewResultUnreadable, "pr", j.pr, "head", l.Subject, "err", err)
	if err := s.clearReview(ctx, p, j.pr); err != nil {
		return err
	}
	cause := fmt.Errorf("%s: %w", ReviewResultUnreadable, err)
	return s.reviewEnd(ctx, p, j.run, model.EventReviewFailed, reviewDetail(j.pr, l.Subject, cause), s.d.Clock.Now(),
		reviewResult{})
}

// clearReview removes the worktree a cut-off review of PR pr left.
func (s *Scheduler) clearReview(ctx context.Context, p config.Project, pr int) error {
	if s.d.Reviewer == nil {
		return nil
	}
	if err := s.d.Reviewer.Clear(ctx, p, pr); err != nil {
		return fmt.Errorf("clear the review worktree of #%d: %w", pr, err)
	}
	return nil
}
