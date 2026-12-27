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
	// RunEnd reads how the newest attempt of run ended, a cancel having been sent at stop.
	RunEnd(ctx context.Context, repo string, run RunAttempt, stop time.Time) (RunEnd, error)
}

// RunEnd is how a workflow run ended (see SCENARIOS GH-123, GH-124).
type RunEnd struct {
	// Cut says only the cancel ended it: its newest attempt is the asked one, every cancelled job ended after the stop,
	// and each job that failed started after one of them ended. An equal or unknown time counts against the cancel.
	Cut bool
	// Cancelled says the run or one of its jobs ended cancelled, whoever did it.
	Cancelled bool
	// Ended is when it ended by the forge's clock.
	Ended time.Time
}

// RunCanceler stops a workflow run (see SCENARIOS GH-121).
type RunCanceler interface {
	// CancelRun cancels run id in repo and reports whether the forge accepted it; a run that has already ended is no error
	// and not accepted.
	CancelRun(ctx context.Context, repo string, id int64) (accepted bool, err error)
}
