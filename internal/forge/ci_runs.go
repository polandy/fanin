package forge

import (
	"context"
	"time"
)

// EventPullRequest is the event of a workflow run a pull request started.
const EventPullRequest = "pull_request"

// WorkflowRun is one CI run of a commit (see SCENARIOS GH-121).
type WorkflowRun struct {
	ID int64
	// Attempt is the run's newest attempt, counted from 1.
	Attempt int64
	// Event is what started the run, such as EventPullRequest; Branch is the branch it ran for.
	Event, Branch string
	// Done says the run ended; Cancelled and Failed say it was concluded as cancelled or failed.
	Done, Cancelled, Failed bool
}

// RunAttempt is one attempt of a workflow run; a rerun keeps the ID and counts the attempt up.
type RunAttempt struct{ ID, Attempt int64 }

// RunLister lists the workflow runs of a commit.
type RunLister interface {
	// HeadRuns returns every run on sha; a read that fails or may be cut short is an error, never a shorter list.
	HeadRuns(ctx context.Context, repo, sha string) ([]WorkflowRun, error)
	// RunCutShort reports whether only a cancel sent at stop ended run, and when its latest attempt ended by the forge's
	// clock: that attempt is run's, every cancelled job ended after stop, and each job that failed started after one of
	// them ended. An equal or unknown time counts against the cancel (see SCENARIOS GH-123, GH-124).
	RunCutShort(ctx context.Context, repo string, run RunAttempt, stop time.Time) (cut bool, ended time.Time, err error)
}

// RunCanceler stops a workflow run (see SCENARIOS GH-121).
type RunCanceler interface {
	// CancelRun cancels run id in repo and reports whether the forge accepted it; a run that has already ended is no error
	// and not accepted.
	CancelRun(ctx context.Context, repo string, id int64) (accepted bool, err error)
}
