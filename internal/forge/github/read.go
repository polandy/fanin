package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// ListLimit is the most open PRs ListOpen reads per repo.
const ListLimit = 1000

const (
	viewFields = "number,title,body,url,state,mergeable,isDraft,headRefName,headRefOid,baseRefName,statusCheckRollup"
	listFields = "number,title,url,state,headRefName,headRefOid,baseRefName,isCrossRepository"

	typeCheckRun      = "CheckRun"
	typeStatusContext = "StatusContext"
	runCompleted      = "COMPLETED"
	runInProgress     = "IN_PROGRESS"
	// contextExpected is a required status nobody posted yet; it has no time.
	contextExpected = "EXPECTED"
)

// Check run conclusions and commit status states as GitHub spells them.
var (
	conclusionStates = map[string]forge.CheckState{
		"SUCCESS": forge.CheckSuccess, "NEUTRAL": forge.CheckSuccess, "SKIPPED": forge.CheckSkipped,
		"CANCELLED": forge.CheckCancelled, "FAILURE": forge.CheckFailure, "TIMED_OUT": forge.CheckFailure,
		"ACTION_REQUIRED": forge.CheckFailure, "STARTUP_FAILURE": forge.CheckFailure, "STALE": forge.CheckFailure,
	}
	contextStates = map[string]forge.CheckState{
		"SUCCESS": forge.CheckSuccess, "PENDING": forge.CheckPending, contextExpected: forge.CheckPending,
		"FAILURE": forge.CheckFailure, "ERROR": forge.CheckFailure,
	}
	prStates   = []forge.PRState{forge.StateOpen, forge.StateClosed, forge.StateMerged}
	mergeables = []forge.Mergeable{forge.MergeableYes, forge.MergeableConflicted, forge.MergeableUnknown}
)

type prJSON struct {
	Number      int         `json:"number"`
	Title       string      `json:"title"`
	Body        string      `json:"body"`
	URL         string      `json:"url"`
	State       string      `json:"state"`
	Mergeable   string      `json:"mergeable"`
	IsDraft     bool        `json:"isDraft"`
	HeadRefName string      `json:"headRefName"`
	HeadRefOid  string      `json:"headRefOid"`
	BaseRefName string      `json:"baseRefName"`
	IsCrossRepo bool        `json:"isCrossRepository"`
	Rollup      []checkJSON `json:"statusCheckRollup"`
}

type checkJSON struct {
	Type       string `json:"__typename"`
	Name       string `json:"name"`
	Workflow   string `json:"workflowName"`
	CheckSuite *struct {
		WorkflowRun *struct {
			Workflow struct {
				Name string `json:"name"`
			} `json:"workflow"`
		} `json:"workflowRun"`
	} `json:"checkSuite"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	StartedAt   string `json:"startedAt"`
	CompletedAt string `json:"completedAt"`
	DetailsURL  string `json:"detailsUrl"`
	Context     string `json:"context"`
	State       string `json:"state"`
	CreatedAt   string `json:"createdAt"`
	Description string `json:"description"`
}

// PR reads one pull request; any missing or unknown field is forge.ErrUnreadable (see SCENARIOS GH-5).
func (c *Client) PR(ctx context.Context, repo string, number int) (forge.PR, error) {
	if pr, ok := c.cache.view(prKey{repo, number}, c.clock.Now()); ok {
		return pr, nil
	}
	out, err := c.gh(ctx, nil, "pr", "view", strconv.Itoa(number), "--repo", repo, "--json", viewFields)
	if err != nil {
		return forge.PR{}, err
	}
	var raw prJSON
	if err := decodeStrict(out, &raw); err != nil {
		return forge.PR{}, fmt.Errorf("%w: gh pr view %s#%d: %w", forge.ErrUnreadable, repo, number, err)
	}
	if raw.Number != number || raw.Mergeable == "" {
		return forge.PR{}, fmt.Errorf("%w: gh pr view %s#%d answered PR %d mergeable %q", forge.ErrUnreadable, repo,
			number, raw.Number, raw.Mergeable)
	}
	pr, err := convertPR(repo, raw)
	if err != nil {
		return forge.PR{}, err
	}
	pr.Checks = make([]forge.Check, 0, len(raw.Rollup))
	for i, rc := range raw.Rollup {
		ch, err := convertCheck(rc)
		if err != nil {
			return forge.PR{}, fmt.Errorf("%w: %s#%d check %d: %w", forge.ErrUnreadable, repo, number, i, err)
		}
		pr.Checks = append(pr.Checks, ch)
	}
	pr.Checks = forge.LatestPerCheck(pr.Checks)
	c.cache.keepView(pr, c.clock.Now())
	return pr, nil
}

// ListOpen lists the open pull requests of repo, without checks.
func (c *Client) ListOpen(ctx context.Context, repo string) ([]forge.PR, error) {
	out, err := c.gh(ctx, nil, "pr", "list", "--repo", repo, "--state", "open",
		"--limit", strconv.Itoa(ListLimit), "--json", listFields)
	if err != nil {
		return nil, err
	}
	var raws []prJSON
	if err := decodeStrict(out, &raws); err != nil {
		return nil, fmt.Errorf("%w: gh pr list %s: %w", forge.ErrUnreadable, repo, err)
	}
	prs := make([]forge.PR, 0, len(raws))
	for _, raw := range raws {
		pr, err := convertPR(repo, raw)
		if err != nil {
			return nil, err
		}
		prs = append(prs, pr)
	}
	c.cache.noteHeads(prs)
	return prs, nil
}

// Files lists every path the pull request changes, paginated through the REST API.
func (c *Client) Files(ctx context.Context, repo string, number int) ([]string, error) {
	out, err := c.ghHead(ctx, repo, number, "api", "--paginate", fmt.Sprintf("repos/%s/pulls/%d/files", repo, number),
		"--jq", ".[].filename")
	if err != nil {
		return nil, err
	}
	files := []string{}
	for line := range strings.Lines(string(out)) {
		path := strings.TrimRight(line, "\r\n")
		if path == "" {
			return nil, fmt.Errorf("%w: files of %s#%d: empty path in the answer", forge.ErrUnreadable, repo, number)
		}
		files = append(files, path)
	}
	return files, nil
}

// AddedFiles lists the paths the pull request adds; an empty path is forge.ErrUnreadable.
func (c *Client) AddedFiles(ctx context.Context, repo string, number int) ([]string, error) {
	out, err := c.ghHead(ctx, repo, number, "api", "--paginate", fmt.Sprintf("repos/%s/pulls/%d/files", repo, number),
		"--jq", `.[] | select(.status == "added") | .filename`)
	if err != nil {
		return nil, err
	}
	files := []string{}
	for line := range strings.Lines(string(out)) {
		path := strings.TrimRight(line, "\r\n")
		if path == "" {
			return nil, fmt.Errorf("%w: added files of %s#%d: empty path in the answer", forge.ErrUnreadable, repo, number)
		}
		files = append(files, path)
	}
	return files, nil
}

type commitsJSON struct {
	Commits []struct {
		Headline string `json:"messageHeadline"`
		Body     string `json:"messageBody"`
	} `json:"commits"`
}

// Commits reads the commit messages of the pull request, oldest first.
func (c *Client) Commits(ctx context.Context, repo string, number int) ([]string, error) {
	out, err := c.ghHead(ctx, repo, number, "pr", "view", strconv.Itoa(number), "--repo", repo, "--json", "commits")
	if err != nil {
		return nil, err
	}
	var raw commitsJSON
	if err := decodeStrict(out, &raw); err != nil {
		return nil, fmt.Errorf("%w: gh pr view %s#%d commits: %w", forge.ErrUnreadable, repo, number, err)
	}
	messages := make([]string, 0, len(raw.Commits))
	for _, cm := range raw.Commits {
		messages = append(messages, strings.TrimRight(cm.Headline+"\n\n"+cm.Body, "\n"))
	}
	return messages, nil
}

// Patches reads the diff of the pull request and splits it per file.
func (c *Client) Patches(ctx context.Context, repo string, number int) ([]forge.FilePatch, error) {
	out, err := c.ghHead(ctx, repo, number, "pr", "diff", strconv.Itoa(number), "--repo", repo)
	if err != nil {
		return nil, err
	}
	patches, err := forge.SplitDiff(string(out))
	if err != nil {
		return nil, fmt.Errorf("diff of %s#%d: %w", repo, number, err)
	}
	return patches, nil
}

// commentsJQ prints one compact JSON object per comment, so a body's newlines stay inside its line.
const commentsJQ = ".[] | {id, body, html_url} | @json"

type commentJSON struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
	URL  string `json:"html_url"`
}

// Comments lists the conversation comments of the pull request in post order, paginated through the REST API.
func (c *Client) Comments(ctx context.Context, repo string, number int) ([]forge.Comment, error) {
	out, err := c.gh(ctx, nil, "api", "--paginate", fmt.Sprintf("repos/%s/issues/%d/comments", repo, number),
		"--jq", commentsJQ)
	if err != nil {
		return nil, err
	}
	comments := []forge.Comment{}
	for line := range strings.Lines(string(out)) {
		var raw commentJSON
		if err := decodeStrict([]byte(line), &raw); err != nil {
			return nil, fmt.Errorf("%w: comments of %s#%d: %w", forge.ErrUnreadable, repo, number, err)
		}
		if raw.ID <= 0 || raw.URL == "" {
			return nil, fmt.Errorf("%w: comments of %s#%d: comment without id or html_url", forge.ErrUnreadable, repo,
				number)
		}
		comments = append(comments, forge.Comment{ID: raw.ID, Body: raw.Body, URL: raw.URL})
	}
	return comments, nil
}

// decodeStrict decodes one JSON value and rejects empty output and trailing data.
func decodeStrict(out []byte, v any) error {
	if len(bytes.TrimSpace(out)) == 0 {
		return errors.New("empty output")
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after the JSON value")
	}
	return nil
}

// convertPR checks the fields every PR answer carries (see SCENARIOS GH-14: the head branch must be readable).
func convertPR(repo string, raw prJSON) (forge.PR, error) {
	state, okState := oneOf(raw.State, prStates)
	pr := forge.PR{
		Repo: repo, Number: raw.Number, Title: raw.Title, Body: raw.Body, URL: raw.URL, State: state, Draft: raw.IsDraft,
		HeadBranch: raw.HeadRefName, HeadSHA: raw.HeadRefOid, BaseBranch: raw.BaseRefName, Fork: raw.IsCrossRepo,
	}
	if raw.Mergeable != "" {
		m, ok := oneOf(raw.Mergeable, mergeables)
		if !ok {
			return forge.PR{}, fmt.Errorf("%w: %s#%d mergeable %q", forge.ErrUnreadable, repo, raw.Number, raw.Mergeable)
		}
		pr.Mergeable = m
	}
	switch {
	case raw.Number <= 0:
		return forge.PR{}, fmt.Errorf("%w: %s: PR number %d", forge.ErrUnreadable, repo, raw.Number)
	case !okState:
		return forge.PR{}, fmt.Errorf("%w: %s#%d state %q", forge.ErrUnreadable, repo, raw.Number, raw.State)
	case raw.HeadRefName == "" || raw.HeadRefOid == "" || raw.BaseRefName == "":
		return forge.PR{}, fmt.Errorf("%w: %s#%d head branch %q sha %q base %q", forge.ErrUnreadable, repo, raw.Number,
			raw.HeadRefName, raw.HeadRefOid, raw.BaseRefName)
	}
	return pr, nil
}

func convertCheck(rc checkJSON) (forge.Check, error) {
	if rc.CheckSuite != nil && rc.CheckSuite.WorkflowRun != nil && rc.Workflow == "" {
		rc.Workflow = rc.CheckSuite.WorkflowRun.Workflow.Name
	}
	switch rc.Type {
	case typeCheckRun:
		if rc.Name == "" {
			return forge.Check{}, errors.New("check run without a name")
		}
		if rc.Status != runCompleted {
			started, err := parseTime(rc.StartedAt, false)
			return forge.Check{Name: rc.Name, Workflow: rc.Workflow, State: forge.CheckPending, UpdatedAt: started, StartedAt: started,
				RunID: runID(rc.DetailsURL), Queued: rc.Status != runInProgress}, err
		}
		state, ok := conclusionStates[rc.Conclusion]
		if !ok {
			return forge.Check{}, fmt.Errorf("check run %q conclusion %q", rc.Name, rc.Conclusion)
		}
		done, err := parseTime(rc.CompletedAt, true)
		if err != nil {
			return forge.Check{}, fmt.Errorf("check run %q completedAt: %w", rc.Name, err)
		}
		started, err := parseTime(rc.StartedAt, false)
		if err != nil {
			return forge.Check{}, fmt.Errorf("check run %q startedAt: %w", rc.Name, err)
		}
		return forge.Check{Name: rc.Name, Workflow: rc.Workflow, State: state, UpdatedAt: done, StartedAt: started,
			RunID: runID(rc.DetailsURL)}, nil
	case typeStatusContext:
		state, ok := contextStates[rc.State]
		if rc.Context == "" || !ok {
			return forge.Check{}, fmt.Errorf("status %q state %q", rc.Context, rc.State)
		}
		at := rc.StartedAt
		if at == "" {
			at = rc.CreatedAt
		}
		// The review verdict is a status; its time decides which head it counts for (see SCENARIOS GH-5).
		expected := rc.State == contextExpected
		posted, err := parseTime(at, !expected)
		if err != nil {
			return forge.Check{}, fmt.Errorf("status %q time: %w", rc.Context, err)
		}
		return forge.Check{Name: rc.Context, State: state, UpdatedAt: posted, Description: rc.Description,
			Expected: expected}, nil
	default:
		return forge.Check{}, fmt.Errorf("unknown check type %q", rc.Type)
	}
}

// runURL is the details url of a GitHub Actions job.
var runURL = regexp.MustCompile(`/actions/runs/([0-9]+)/job/[0-9]+$`)

// runID reads the workflow run id from a check run's details url; any other url is zero.
func runID(detailsURL string) int64 {
	m := runURL.FindStringSubmatch(detailsURL)
	if m == nil {
		return 0
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// parseTime reads an RFC 3339 time; gh prints the zero time for a field that is not set yet.
func parseTime(s string, required bool) (time.Time, error) {
	if s == "" && !required {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("time %q: %w", s, err)
	}
	if required && t.IsZero() {
		return time.Time{}, fmt.Errorf("time %q is not set", s)
	}
	return t, nil
}

func oneOf[T ~string](s string, all []T) (T, bool) {
	for _, v := range all {
		if string(v) == s {
			return v, true
		}
	}
	return "", false
}

// rawAccept makes the contents API answer the file itself instead of its base64 JSON.
const rawAccept = "Accept: application/vnd.github.raw+json"

// File reads path at ref through the contents API.
func (c *Client) File(ctx context.Context, repo, ref, file string) ([]byte, error) {
	if !strings.Contains(repo, "/") || ref == "" || file == "" {
		return nil, fmt.Errorf("%w: file %q of repo %q at ref %q; pass owner/name, a ref and a path",
			forge.ErrInvalidRequest, file, repo, ref)
	}
	segs := strings.Split(file, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	endpoint := "repos/" + repo + "/contents/" + strings.Join(segs, "/") + "?ref=" + url.QueryEscape(ref)
	out, err := c.gh(ctx, nil, "api", "-H", rawAccept, endpoint)
	if err != nil {
		return nil, fmt.Errorf("file %s of %s at %s: %w", file, repo, ref, err)
	}
	return out, nil
}
