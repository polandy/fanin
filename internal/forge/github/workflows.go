package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

var (
	_ forge.Workflows = (*Client)(nil)
	_ forge.FailLogs  = (*Client)(nil)
	_ forge.RunReader = (*Client)(nil)
	_ forge.Rerunner  = (*Client)(nil)

	_ forge.RunLister   = (*Client)(nil)
	_ forge.RunCanceler = (*Client)(nil)
)

const (
	failLogRuns  = "20"
	conclFailure = "failure"
	// conclCancelled is the conclusion of a run that was cancelled.
	conclCancelled = "cancelled"
	failLogFields  = "databaseId,conclusion"
)

// FailedLog returns the redacted tail of the failed steps' log of the newest failed run on sha, else of the failed
// jobs of a run still in progress (SCENARIOS GH-76).
func (c *Client) FailedLog(ctx context.Context, repo, sha string, max int) (string, error) {
	out, err := c.gh(ctx, nil, "run", "list", "--repo", repo, "--commit", sha, "--limit", failLogRuns,
		"--json", failLogFields)
	if err != nil {
		return "", err
	}
	var runs []struct {
		DatabaseID int64  `json:"databaseId"`
		Conclusion string `json:"conclusion"`
	}
	if err := json.Unmarshal(out, &runs); err != nil {
		return "", fmt.Errorf("forge: gh run list of %s on %s: %w", repo, sha, err)
	}
	pending := false
	for _, r := range runs {
		if r.Conclusion == "" {
			pending = true
		}
		if r.Conclusion != conclFailure {
			continue
		}
		if r.DatabaseID <= 0 {
			return "", fmt.Errorf("forge: gh run list of %s on %s: run id %d", repo, sha, r.DatabaseID)
		}
		log, err := c.gh(ctx, nil, "run", "view", strconv.FormatInt(r.DatabaseID, 10), "--repo", repo, "--log-failed")
		if err != nil {
			return "", err
		}
		return forge.Redact(cutLog(string(log), max)), nil
	}
	for _, r := range runs {
		if r.Conclusion != "" || r.DatabaseID <= 0 {
			continue
		}
		log, err := c.failedJobsLog(ctx, repo, r.DatabaseID)
		if err != nil {
			return "", err
		}
		if log != "" {
			return forge.Redact(cutLog(log, max)), nil
		}
	}
	if pending {
		return "", fmt.Errorf("%w: a run in %s on %s has not concluded; its log is read once it has", forge.ErrRunPending,
			repo, sha)
	}
	return "", fmt.Errorf("%w: no failed run in %s on %s", forge.ErrNotFound, repo, sha)
}

// runStateFields is what Runs reads of each run; completed is the one status that is not active.
const (
	runStateFields = "status,updatedAt,conclusion,databaseId"
	statusDone     = "completed"
	// startupFailure is the conclusion of a run the forge could not start (see SCENARIOS GH-56).
	startupFailure = "startup_failure"
)

// Runs reports whether a workflow run on sha is queued or in progress, and when the newest run last changed.
func (c *Client) Runs(ctx context.Context, repo, sha string) (forge.RunState, error) {
	out, err := c.gh(ctx, nil, "run", "list", "--repo", repo, "--commit", sha, "--limit", failLogRuns,
		"--json", runStateFields)
	if err != nil {
		return forge.RunState{}, err
	}
	var runs []struct {
		Status     string    `json:"status"`
		UpdatedAt  time.Time `json:"updatedAt"`
		Conclusion string    `json:"conclusion"`
		ID         int64     `json:"databaseId"`
	}
	if err := json.Unmarshal(out, &runs); err != nil {
		return forge.RunState{}, fmt.Errorf("%w: gh run list of %s on %s: %w", forge.ErrUnreadable, repo, sha, err)
	}
	var st forge.RunState
	for _, r := range runs {
		if r.Status == "" {
			return forge.RunState{}, fmt.Errorf("%w: gh run list of %s on %s: a run without status", forge.ErrUnreadable,
				repo, sha)
		}
		st.Active = st.Active || r.Status != statusDone
		if r.Status == statusDone && r.Conclusion == startupFailure {
			st.StartupFailed = append(st.StartupFailed, r.ID)
		}
		if r.Status == statusDone && r.Conclusion == conclFailure {
			st.Failed = append(st.Failed, r.ID)
		}
		if r.UpdatedAt.After(st.LastActivity) {
			st.LastActivity = r.UpdatedAt
		}
	}
	return st, nil
}

// timeoutBlockMax is how many bytes from a go test timeout panic line cutLog keeps with the tail: the panic line
// and the "running tests:" block that follows it.
const timeoutBlockMax = 4 << 10

// timeoutPanic marks the line of a go test timeout; its "running tests:" block names the hung test.
const timeoutPanic = "panic: test timed out after"

// cutLog keeps at most max bytes of s, a cut one led by digest.CutMark: the tail, and when a go test timeout block lies before the tail, that
// block in front of it, so the hung test is never cut away.
func cutLog(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return digest.CutMark + cutBody(s, max-len(digest.CutMark))
}

// cutBody is cutLog without the mark, for an s longer than max.
func cutBody(s string, max int) string {
	i := strings.Index(s, timeoutPanic)
	if i < 0 {
		return tailOf(s, max)
	}
	start := strings.LastIndexByte(s[:i], '\n') + 1
	block := s[start:min(start+timeoutBlockMax, len(s))]
	if end := strings.LastIndexByte(block, '\n'); end >= 0 && len(block) == timeoutBlockMax {
		block = block[:end+1]
	}
	if len(s)-max <= start || len(block) >= max {
		return tailOf(s, max)
	}
	tail := tailOf(s, max-len(block))
	if j := strings.IndexByte(tail, '\n'); j >= 0 {
		tail = tail[j+1:]
	}
	return block + tail
}

// tailOf keeps at most max bytes from the end of s, never splitting a rune.
func tailOf(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	for !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

// LatestRun returns the newest run of the workflow file on sha; forge.ErrNotFound when it has none yet.
func (c *Client) LatestRun(ctx context.Context, repo, workflow, sha string) (int64, error) {
	out, err := c.gh(ctx, nil, "run", "list", "--repo", repo, "--workflow", workflow, "--commit", sha,
		"--limit", "1", "--json", "databaseId")
	if err != nil {
		return 0, err
	}
	var runs []struct {
		DatabaseID int64 `json:"databaseId"`
	}
	if err := json.Unmarshal(out, &runs); err != nil {
		return 0, fmt.Errorf("forge: gh run list of %s in %s: %w", workflow, repo, err)
	}
	if len(runs) == 0 {
		return 0, fmt.Errorf("%w: no run of %s in %s on %s", forge.ErrNotFound, workflow, repo, sha)
	}
	if runs[0].DatabaseID <= 0 {
		return 0, fmt.Errorf("forge: gh run list of %s in %s: run id %d", workflow, repo, runs[0].DatabaseID)
	}
	return runs[0].DatabaseID, nil
}

// WatchRunTimeout bounds one `gh run watch`, which waits for a whole workflow run.
const WatchRunTimeout = 6 * time.Hour

// Rerun reruns every job of run id in repo (see SCENARIOS GH-56).
func (c *Client) Rerun(ctx context.Context, repo string, id int64) error {
	if _, err := c.ghWrite(ctx, nil, "run", "rerun", strconv.FormatInt(id, 10), "--repo", repo); err != nil {
		return fmt.Errorf("forge: rerun of run %d in %s: %w", id, repo, err)
	}
	return nil
}

// HeadRuns lists the workflow runs on sha; a full page may hide one and is an error (see SCENARIOS GH-121).
func (c *Client) HeadRuns(ctx context.Context, repo, sha string) ([]forge.WorkflowRun, error) {
	out, err := c.gh(ctx, nil, "run", "list", "--repo", repo, "--commit", sha, "--limit", strconv.Itoa(RunsPage),
		"--json", "databaseId,attempt,event,headBranch,status,conclusion")
	if err != nil {
		return nil, err
	}
	var raws []struct {
		ID         int64  `json:"databaseId"`
		Attempt    int64  `json:"attempt"`
		Event      string `json:"event"`
		Branch     string `json:"headBranch"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	}
	if err := json.Unmarshal(out, &raws); err != nil {
		return nil, fmt.Errorf("%w: gh run list of %s on %s: %w", forge.ErrUnreadable, repo, sha, err)
	}
	if len(raws) >= RunsPage {
		return nil, fmt.Errorf("%w: gh run list of %s on %s: %d runs fill the page", forge.ErrUnreadable,
			repo, sha, len(raws))
	}
	runs := make([]forge.WorkflowRun, len(raws))
	for i, r := range raws {
		if r.ID <= 0 || r.Attempt <= 0 || r.Event == "" || r.Status == "" ||
			r.Status == statusDone && r.Conclusion == "" {
			return nil, fmt.Errorf("%w: gh run list of %s on %s: run id %d attempt %d event %q status %q",
				forge.ErrUnreadable, repo, sha, r.ID, r.Attempt, r.Event, r.Status)
		}
		runs[i] = forge.WorkflowRun{ID: r.ID, Attempt: r.Attempt, Event: r.Event, Branch: r.Branch,
			Done:      r.Status == statusDone,
			Cancelled: r.Status == statusDone && r.Conclusion == conclCancelled,
			Failed:    r.Status == statusDone && r.Conclusion == conclFailure}
	}
	return runs, nil
}

// runEndJSON is what RunEnd reads of an ended run.
type runEndJSON struct {
	Attempt    int64     `json:"attempt"`
	Conclusion string    `json:"conclusion"`
	UpdatedAt  time.Time `json:"updatedAt"`
	Jobs       []struct {
		Conclusion  string    `json:"conclusion"`
		StartedAt   time.Time `json:"startedAt"`
		CompletedAt time.Time `json:"completedAt"`
	} `json:"jobs"`
}

// RunEnd reads how run ended, a cancel having been sent at stop (SCENARIOS GH-123, GH-124).
func (c *Client) RunEnd(ctx context.Context, repo string, run forge.RunAttempt, stop time.Time) (forge.RunEnd, error) {
	out, err := c.gh(ctx, nil, "run", "view", strconv.FormatInt(run.ID, 10), "--repo", repo, "--json",
		"attempt,conclusion,updatedAt,jobs")
	if err != nil {
		return forge.RunEnd{}, err
	}
	var end runEndJSON
	if err := json.Unmarshal(out, &end); err != nil {
		return forge.RunEnd{}, fmt.Errorf("%w: gh jobs of run %d in %s: %w", forge.ErrUnreadable, run.ID, repo, err)
	}
	if end.UpdatedAt.IsZero() {
		return forge.RunEnd{}, fmt.Errorf("%w: gh run view of run %d in %s: no updatedAt", forge.ErrUnreadable, run.ID,
			repo)
	}
	return forge.RunEnd{Cut: end.Attempt == run.Attempt && end.cutShort(stop), Cancelled: end.cancelled(),
		Ended: end.ended()}, nil
}

// cancelled reports whether the run or one of its jobs ended cancelled.
func (r runEndJSON) cancelled() bool {
	for _, j := range r.Jobs {
		if j.Conclusion == conclCancelled {
			return true
		}
	}
	return r.Conclusion == conclCancelled
}

// ended is the latest time the run or one of its jobs names.
func (r runEndJSON) ended() time.Time {
	end := r.UpdatedAt
	for _, j := range r.Jobs {
		if j.CompletedAt.After(end) {
			end = j.CompletedAt
		}
	}
	return end
}

// cutShort reports whether only a cancel sent at stop ended r. A job cancelled no later than stop ended by itself, as
// did a failed one that started no later than the first job the cancel ended; an unknown conclusion or time counts so.
func (r runEndJSON) cutShort(stop time.Time) bool {
	var first time.Time
	for _, j := range r.Jobs {
		if j.Conclusion != conclCancelled {
			continue
		}
		if !j.CompletedAt.After(stop) {
			return false
		}
		if first.IsZero() || j.CompletedAt.Before(first) {
			first = j.CompletedAt
		}
	}
	for _, j := range r.Jobs {
		state, known := conclusionStates[strings.ToUpper(j.Conclusion)]
		if known && state != forge.CheckFailure {
			continue
		}
		if first.IsZero() || !j.StartedAt.After(first) {
			return false
		}
	}
	return r.Conclusion == conclCancelled || !first.IsZero()
}

// endedRunMarker is what gh answers to the cancel of a run that has already ended.
const endedRunMarker = "cancel a workflow run that is completed"

// CancelRun cancels run id in repo; one that has already ended is no error and not accepted (SCENARIOS GH-121, GH-124).
func (c *Client) CancelRun(ctx context.Context, repo string, id int64) (accepted bool, err error) {
	_, err = c.ghWrite(ctx, nil, "run", "cancel", strconv.FormatInt(id, 10), "--repo", repo)
	if err == nil || strings.Contains(err.Error(), endedRunMarker) {
		return err == nil, nil
	}
	return false, fmt.Errorf("forge: cancel of run %d in %s: %w", id, repo, err)
}

// WatchRun waits for the run to end; a run that did not succeed is forge.ErrRunFailed.
func (c *Client) WatchRun(ctx context.Context, repo string, id int64) error {
	argv := []string{Program, "run", "watch", strconv.FormatInt(id, 10), "--repo", repo, "--exit-status"}
	_, err := c.runner.Run(ctx, Authed(runtime.Cmd{Argv: argv, Timeout: WatchRunTimeout}, c.token))
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("forge: gh run watch %d: %w", id, ctxErr)
	}
	var exit *runtime.ExitError
	if !errors.As(err, &exit) {
		return forge.RedactError(fmt.Errorf("forge: gh run watch %d: %w", id, err))
	}
	tail := forge.Redact(exit.StderrTail)
	if containsAny(tail, networkMarkers) {
		return fmt.Errorf("%w: gh run watch %d: exit %d: %s", forge.ErrNetwork, id, exit.Code, tail)
	}
	return fmt.Errorf("%w: run %d in %s: exit %d: %s", forge.ErrRunFailed, id, repo, exit.Code, tail)
}
