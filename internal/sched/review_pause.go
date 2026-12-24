package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The texts of a review pause whose save moved the PR head (SCENARIOS AW-65).
const (
	// SavedHeadDetail is the task detail of a review pause that ends because the save pushed head %s after head %s was gated.
	SavedHeadDetail = "the saved work moved the PR head to %s, the review was of %s: the PR is gated again"
	// headUnreadPart is the work_saved part of a head that could not be read after the save.
	headUnreadPart = "PR head unreadable after the save: %v"
)

// reviewPause is a pause on a review verdict of head gated of PR pr; its run stays reported until the save shows
// whether the head moved. saved is the head on origin after the save, "" when it is unread.
type reviewPause struct {
	pr                   int
	branch, gated, saved string
	detail               string
}

// pauseReview pauses run's task on a review verdict and saves its work like toOwner. A save that moves the PR head
// past the reviewed one sends the task back to the gate instead of asking the owner (SCENARIOS AW-65).
func (s *Scheduler) pauseReview(ctx context.Context, p config.Project, run model.Run, cause model.StopCause,
	detail string) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	live, err := s.unclosedRuns()
	if err != nil {
		return err
	}
	if !live[run.ID] {
		// The worker is closed and its work saved: nothing is left that could move the head.
		run.Worker.Pane = ""
	}
	last, pr, ok := gatedPR(task, runs)
	gated := s.heads.gated[run.TaskID]
	if !ok || last.ID != run.ID || last.State != model.RunReported || gated == "" || run.Worker.Pane == "" {
		return s.toOwner(ctx, p, run, model.TaskPaused, cause, detail)
	}
	tree, ok := s.savingTree(ctx, p, run)
	if !ok {
		return s.toOwner(ctx, p, run, model.TaskPaused, cause, detail)
	}
	if err := s.parkKeeping(ctx, p, run, cause, fixedDetail(detail)); err != nil {
		return err
	}
	s.saveClosed(ctx, p, run, tree, &reviewPause{pr: pr, gated: gated, detail: detail})
	return nil
}

// readHead reads the head of branch on origin after the save, off the loop, and returns the work_saved detail with
// an unreadable head named; a nil pause reads nothing.
func (rp *reviewPause) readHead(ctx context.Context, bw BranchWork, tree, branch, detail string) string {
	if rp == nil {
		return detail
	}
	head, err := bw.RemoteHead(ctx, tree, branch)
	if err != nil {
		return detail + "; " + fmt.Sprintf(headUnreadPart, err)
	}
	rp.branch, rp.saved = branch, head
	return detail
}

// settle ends the pause in tx: a moved head puts the task back to running for its gate, any other ends the run as a
// pause does. It reports whether the task is gated again; a task or run that moved on meanwhile is left alone.
func (rp *reviewPause) settle(ctx context.Context, tx *store.Tx, run model.Run) (bool, error) {
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil || task.State != model.TaskPaused {
		return false, err
	}
	cur, err := tx.LatestRun(ctx, run.TaskID)
	if err != nil || cur.ID != run.ID || cur.State != model.RunReported {
		return false, err
	}
	if rp.saved == "" || rp.saved == rp.gated {
		return false, endRun(ctx, tx, run.ID, rp.detail)
	}
	detail := fmt.Sprintf(SavedHeadDetail, rp.saved, rp.gated)
	if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, detail); err != nil {
		return false, err
	}
	if !holdsPR(cur) {
		return true, nil
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateRetried, Project: task.Project, TaskID: task.ID,
		RunID: run.ID, Detail: detail})
	return true, err
}

// holdsPR reports whether run itself reported a PR, so its gate_retried event gates it; a run a head move reported
// holds none.
func holdsPR(run model.Run) bool { return run.Result != nil && run.Result.Kind == model.ResultDonePR }

// gateSaved makes the next head read of the task expect the saved head, and reads it at once for a run whose
// gate_retried event would not.
func (s *Scheduler) gateSaved(ctx context.Context, p config.Project, run model.Run, rp *reviewPause) {
	s.expected[run.TaskID] = expectedHead{run: run.ID, branch: rp.branch, sha: rp.saved, old: rp.gated}
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err == nil && !holdsPR(cur) {
		err = s.checkHead(ctx, p, cur, rp.pr)
	}
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: gate the saved head of #%d of %s: %w", rp.pr, run.TaskID, err))
	}
}

// endUnsaved ends the run of review pause rp whose worker could not be stopped, as any other pause does at once.
func (s *Scheduler) endUnsaved(ctx context.Context, run model.Run, rp *reviewPause) {
	if rp == nil {
		return
	}
	rp.saved = ""
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := rp.settle(ctx, tx, run)
		return err
	})
	s.unwatch(run.ID)
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: end the paused run %s: %w", run.ID, err))
	}
}
