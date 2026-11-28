package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// ArtifactsPage is the most artifacts of one name Artifact reads; GitHub lists the newest first.
const ArtifactsPage = 100

// RunsPage is the most CI runs on a commit FailedLogs reads.
const RunsPage = 100

var (
	_ forge.Artifacts = (*Client)(nil)
	_ forge.CILogs    = (*Client)(nil)
)

type artifactsJSON struct {
	Artifacts []struct {
		ID          int64  `json:"id"`
		Name        string `json:"name"`
		Size        int64  `json:"size_in_bytes"`
		Expired     bool   `json:"expired"`
		WorkflowRun struct {
			ID      int64  `json:"id"`
			HeadSHA string `json:"head_sha"`
		} `json:"workflow_run"`
	} `json:"artifacts"`
}

// Artifact returns the newest unexpired artifact name of a run on sha (see SCENARIOS OC-10).
func (c *Client) Artifact(ctx context.Context, repo, sha, name string) (forge.Artifact, error) {
	path := fmt.Sprintf("repos/%s/actions/artifacts?name=%s&per_page=%d", repo, url.QueryEscape(name), ArtifactsPage)
	out, err := c.gh(ctx, nil, "api", path)
	if err != nil {
		return forge.Artifact{}, err
	}
	var raw artifactsJSON
	if err := json.Unmarshal(out, &raw); err != nil {
		return forge.Artifact{}, fmt.Errorf("%w: gh api artifacts %q of %s: %w", forge.ErrUnreadable, name, repo, err)
	}
	if raw.Artifacts == nil {
		return forge.Artifact{}, fmt.Errorf("%w: gh api artifacts %q of %s has no artifacts list", forge.ErrUnreadable,
			name, repo)
	}
	for _, a := range raw.Artifacts {
		if a.Name != name || a.Expired || a.WorkflowRun.HeadSHA != sha {
			continue
		}
		if a.ID <= 0 || a.WorkflowRun.ID <= 0 || a.Size < 0 {
			return forge.Artifact{}, fmt.Errorf("%w: artifact %q of %s: id %d run %d size %d", forge.ErrUnreadable,
				name, repo, a.ID, a.WorkflowRun.ID, a.Size)
		}
		return forge.Artifact{ID: a.ID, RunID: a.WorkflowRun.ID, Name: a.Name, Size: a.Size}, nil
	}
	return forge.Artifact{}, fmt.Errorf("%w: no unexpired artifact %q of a run on %s in %s; check that CI uploads it",
		forge.ErrNotFound, name, sha, repo)
}

// DownloadArtifact unpacks a into dir with gh run download.
func (c *Client) DownloadArtifact(ctx context.Context, repo string, a forge.Artifact, dir string) error {
	_, err := c.gh(ctx, nil, "run", "download", strconv.FormatInt(a.RunID, 10), "--repo", repo, "--name", a.Name,
		"--dir", dir)
	return err
}

// FailedLogs returns the redacted failed-step log of every run on sha that did not succeed (see SCENARIOS OC-9).
func (c *Client) FailedLogs(ctx context.Context, repo, sha string) ([]forge.RunLog, error) {
	out, err := c.gh(ctx, nil, "run", "list", "--repo", repo, "--commit", sha, "--limit", strconv.Itoa(RunsPage),
		"--json", "databaseId,name,conclusion")
	if err != nil {
		return nil, err
	}
	var runs []struct {
		ID         int64  `json:"databaseId"`
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	}
	if err := json.Unmarshal(out, &runs); err != nil {
		return nil, fmt.Errorf("%w: gh run list of %s on %s: %w", forge.ErrUnreadable, repo, sha, err)
	}
	logs := []forge.RunLog{}
	for _, r := range runs {
		if st := conclusionStates[strings.ToUpper(r.Conclusion)]; st != forge.CheckFailure && st != forge.CheckCancelled {
			continue
		}
		if r.ID <= 0 {
			return nil, fmt.Errorf("%w: gh run list of %s on %s: run id %d", forge.ErrUnreadable, repo, sha, r.ID)
		}
		text, err := c.gh(ctx, nil, "run", "view", strconv.FormatInt(r.ID, 10), "--repo", repo, "--log-failed")
		if err != nil {
			return nil, err
		}
		logs = append(logs, forge.RunLog{ID: r.ID, Name: r.Name, Text: forge.Redact(string(text))})
	}
	return logs, nil
}
