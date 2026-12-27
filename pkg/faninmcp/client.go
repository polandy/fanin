package faninmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// maxErrorBody caps how much of an error answer the client reads.
const maxErrorBody = 64 << 10

// ErrAnswer is a 2xx answer of the daemon the client cannot read.
var ErrAnswer = errors.New("faninmcp: unreadable daemon answer")

// ErrUnreachable is a daemon that refused or reset every connection for the whole retry window.
var ErrUnreachable = errors.New("faninmcp: fanind unreachable")

// The retry of a refused or reset connection: a restart of fanind, e.g. a self-deploy, is waited out.
const (
	// RetryBudget is the total wait before the client gives up on an unreachable daemon.
	RetryBudget = 2 * time.Minute
	// retryFirst is the first wait; it doubles up to retryMax.
	retryFirst = time.Second
	retryMax   = 15 * time.Second
)

// Timer times the retry waits; fanin's clock.Clock is one.
type Timer interface {
	// After returns a channel that receives once d has elapsed.
	After(d time.Duration) <-chan time.Time
}

// ErrConfig is a client built without the daemon URL, run ID or run token.
var ErrConfig = errors.New("faninmcp: incomplete client config")

// ReportPath is the daemon route that takes a run's Report.
func ReportPath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/report" }

// ProgressPath is the daemon route that takes a run's Progress.
func ProgressPath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/progress" }

// UsagePath is the daemon route that takes a run's Usage.
func UsagePath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/usage" }

// Error is a non-2xx answer of the daemon.
type Error struct {
	Status  int
	Code    string
	Message string
}

// Error returns the status, code and message.
func (e *Error) Error() string {
	return fmt.Sprintf("fanind answered %d %s: %s", e.Status, e.Code, e.Message)
}

// Client sends one run's reports to the daemon with the run token.
type Client struct {
	base  string
	run   string
	token string
	http  *http.Client
	timer Timer
	// root is the worktree fanin_pr_images reads files from; empty refuses every file.
	root string
}

// NewClient returns a client for run at baseURL (nil hc: http.DefaultClient); an empty argument is ErrConfig.
func NewClient(baseURL, run, token string, hc *http.Client) (*Client, error) {
	for _, f := range []struct{ env, v string }{{EnvURL, baseURL}, {EnvRunID, run}, {EnvRunToken, token}} {
		if f.v == "" {
			return nil, fmt.Errorf("%w: %s is empty; fanind sets it when it starts the worker", ErrConfig, f.env)
		}
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{base: strings.TrimSuffix(baseURL, "/"), run: run, token: token, http: hc}, nil
}

// WithTimer turns the retry on, timed by t, and returns c; a client without a timer tries once.
func (c *Client) WithTimer(t Timer) *Client {
	c.timer = t
	return c
}

// WithRoot sets the worktree fanin_pr_images reads images from and returns c.
func (c *Client) WithRoot(dir string) *Client {
	c.root = dir
	return c
}

// BaseURL returns the daemon URL the client calls.
func (c *Client) BaseURL() string { return c.base }

// ErrResultFile is a result file the worker named that cannot be read.
var ErrResultFile = errors.New("faninmcp: unreadable result file")

// Report sends the run's result; a file result is read from its path first.
func (c *Client) Report(ctx context.Context, r Report) error {
	if r.Kind == KindFile && r.Content == "" {
		data, err := os.ReadFile(r.File)
		if err != nil {
			return fmt.Errorf("%w: %w; write the report to a .html or .md file and name its path in file",
				ErrResultFile, err)
		}
		r.File, r.Content = filepath.Base(r.File), string(data)
	}
	if len(r.Attachments) > 0 {
		as := make([]Attachment, len(r.Attachments))
		for i, a := range r.Attachments {
			if a.Content == nil {
				data, err := os.ReadFile(a.File)
				if err != nil {
					return fmt.Errorf("%w: %w; name the path of an existing .html or image file in attachments",
						ErrResultFile, err)
				}
				a.Content = data
			}
			a.File = filepath.Base(a.File)
			as[i] = a
		}
		r.Attachments = as
	}
	return c.post(ctx, ReportPath(c.run), r, nil)
}

// Progress sends a heartbeat.
func (c *Client) Progress(ctx context.Context, p Progress) error {
	return c.post(ctx, ProgressPath(c.run), p, nil)
}

// Usage sends the worker's context usage.
func (c *Client) Usage(ctx context.Context, u Usage) error {
	return c.post(ctx, UsagePath(c.run), u, nil)
}

// Verify asks fanind to run the project's verify tier in the run's worktree and waits for the result.
func (c *Client) Verify(ctx context.Context) (VerifyResult, error) {
	var res VerifyResult
	if err := c.postThroughDrain(ctx, VerifyPath(c.run), Verify{}, &res); err != nil {
		return VerifyResult{}, err
	}
	if !slices.Contains(Outcomes, res.Outcome) {
		return VerifyResult{}, fmt.Errorf("%w: POST %s answered outcome %q, want one of %v; update fanin",
			ErrAnswer, VerifyPath(c.run), res.Outcome, Outcomes)
	}
	return res, nil
}

// Ask sends the run's question to the owner through fanind and waits for the answer.
func (c *Client) Ask(ctx context.Context, in Ask) (AskAnswer, error) {
	var res AskAnswer
	if err := c.post(ctx, AskPath(c.run), in, &res); err != nil {
		return AskAnswer{}, err
	}
	if res.Answer == "" {
		return AskAnswer{}, fmt.Errorf("%w: POST %s answered question %q without an answer; update fanin",
			ErrAnswer, AskPath(c.run), res.QuestionID)
	}
	return res, nil
}

// Decide records the run's routine decision through fanind; it never waits for the owner.
func (c *Client) Decide(ctx context.Context, in Decide) (DecideAnswer, error) {
	var res DecideAnswer
	if err := c.post(ctx, DecidePath(c.run), in, &res); err != nil {
		return DecideAnswer{}, err
	}
	if res.DecisionID == "" {
		return DecideAnswer{}, fmt.Errorf("%w: POST %s answered without a decision ID; update fanin",
			ErrAnswer, DecidePath(c.run))
	}
	return res, nil
}

// Reserve takes the next number of a numbered series for the run's task through fanind (SCENARIOS CH-52).
func (c *Client) Reserve(ctx context.Context, in Reserve) (ReserveAnswer, error) {
	var res ReserveAnswer
	if err := c.post(ctx, ReservePath(c.run), in, &res); err != nil {
		return ReserveAnswer{}, err
	}
	if res.Number == "" {
		return ReserveAnswer{}, fmt.Errorf("%w: POST %s answered without a number; update fanin",
			ErrAnswer, ReservePath(c.run))
	}
	return res, nil
}

// post sends body; a 2xx answer is decoded into out, or discarded when out is nil.
func (c *Client) post(ctx context.Context, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("faninmcp: encode %s: %w", path, err)
	}
	resp, err := c.send(ctx, path, b)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 2 {
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				return fmt.Errorf("%w: POST %s: %w", ErrAnswer, path, err)
			}
			return nil
		}
		_, err := io.Copy(io.Discard, resp.Body)
		if err != nil {
			return fmt.Errorf("faninmcp: read the answer of POST %s: %w", path, err)
		}
		return nil
	}
	apiErr := &Error{Status: resp.StatusCode}
	var eb struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if readErr != nil || json.Unmarshal(raw, &eb) != nil {
		apiErr.Message = strings.TrimSpace(string(raw))
		return apiErr
	}
	apiErr.Code, apiErr.Message = eb.Error.Code, eb.Error.Message
	return apiErr
}

// send posts b, waiting out a refused or reset connection with a doubling backoff for RetryBudget.
func (c *Client) send(ctx context.Context, path string, b []byte) (*http.Response, error) {
	var waited time.Duration
	wait := retryFirst
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("faninmcp: build POST %s: %w", path, err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.token)
		resp, err := c.http.Do(req)
		if err == nil {
			return resp, nil
		}
		if c.timer == nil || !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, syscall.ECONNRESET) {
			return nil, fmt.Errorf("faninmcp: POST %s: %w", path, err)
		}
		if waited >= RetryBudget {
			return nil, fmt.Errorf("%w: %s refused or reset every connection for the whole %s window; fanind may be "+
				"down or restarting for a deploy: retry later, or ask the owner if it stays down: %w",
				ErrUnreachable, c.base, RetryBudget, err)
		}
		d := min(wait, RetryBudget-waited)
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("faninmcp: POST %s: %w (fanind at %s was unreachable: %w)", path, ctx.Err(), c.base, err)
		case <-c.timer.After(d):
		}
		waited += d
		wait = min(wait*2, retryMax)
	}
}
