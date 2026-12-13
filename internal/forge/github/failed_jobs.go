package github

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// JobsPage is the most jobs of one run failedJobsLog reads.
const JobsPage = 100

// allowEscapes lets gh api print a job log with its colour codes; without it gh refuses the log.
const allowEscapes = "--allow-escape-sequences"

// byteOrderMark opens the log the jobs endpoint serves.
const byteOrderMark = "\ufeff"

// failedConclusion reports whether a job or step conclusion is one whose log a fix round needs.
func failedConclusion(c string) bool {
	return conclusionStates[strings.ToUpper(c)] == forge.CheckFailure
}

type jobStepJSON struct {
	Name        string    `json:"name"`
	Conclusion  string    `json:"conclusion"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
}

type runJobsJSON struct {
	Jobs []struct {
		ID         int64         `json:"id"`
		Name       string        `json:"name"`
		Status     string        `json:"status"`
		Conclusion string        `json:"conclusion"`
		Steps      []jobStepJSON `json:"steps"`
	} `json:"jobs"`
}

// failedJobsLog is the log of the failed step of every completed, failed job of run id, in the job, step and line
// columns of `gh run view --log-failed`, which refuses while the run is in progress; "" when no job failed yet.
func (c *Client) failedJobsLog(ctx context.Context, repo string, id int64) (string, error) {
	out, err := c.gh(ctx, nil, "api", fmt.Sprintf("repos/%s/actions/runs/%d/jobs?per_page=%d", repo, id, JobsPage))
	if err != nil {
		return "", err
	}
	var raw runJobsJSON
	if err := json.Unmarshal(out, &raw); err != nil {
		return "", fmt.Errorf("%w: gh api jobs of run %d in %s: %w", forge.ErrUnreadable, id, repo, err)
	}
	var b strings.Builder
	for _, j := range raw.Jobs {
		if j.Status != statusDone || !failedConclusion(j.Conclusion) {
			continue
		}
		if j.ID <= 0 {
			return "", fmt.Errorf("%w: gh api jobs of run %d in %s: job id %d", forge.ErrUnreadable, id, repo, j.ID)
		}
		text, err := c.gh(ctx, nil, "api", allowEscapes, fmt.Sprintf("repos/%s/actions/jobs/%d/logs", repo, j.ID))
		if err != nil {
			return "", fmt.Errorf("forge: the log of job %d (%s) of run %d in %s: %w", j.ID, j.Name, id, repo, err)
		}
		step, from, to := "", time.Time{}, time.Time{}
		if i := slices.IndexFunc(j.Steps, func(s jobStepJSON) bool {
			return failedConclusion(s.Conclusion)
		}); i >= 0 {
			s := j.Steps[i]
			step, from, to = s.Name, s.StartedAt.Truncate(time.Second), s.CompletedAt.Truncate(time.Second).Add(time.Second)
		}
		b.WriteString(stepLines(string(text), j.Name, step, from, to))
	}
	return b.String(), nil
}

// stepLines is each line of the job log text stamped inside [from, to), or every line when from is zero or none
// is, prefixed with the job and step columns.
func stepLines(text, job, step string, from, to time.Time) string {
	lines := strings.Split(strings.TrimPrefix(strings.ReplaceAll(text, "\r", ""), byteOrderMark), "\n")
	var kept []string
	if !from.IsZero() {
		in := false
		for _, l := range lines {
			if ts, _, ok := strings.Cut(l, " "); ok {
				if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
					in = !t.Before(from) && t.Before(to)
				}
			}
			if in {
				kept = append(kept, l)
			}
		}
	}
	if len(kept) == 0 {
		kept = lines
	}
	var b strings.Builder
	for _, l := range kept {
		if strings.TrimSpace(l) != "" {
			b.WriteString(job + "\t" + step + "\t" + l + "\n")
		}
	}
	return b.String()
}
