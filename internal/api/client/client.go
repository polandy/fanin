// Package client is the Go client of the fanin HTTP API, used by the fanin CLI.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/polandy/fanin/internal/api/gen"
	"github.com/polandy/fanin/internal/api/wire"
)

// Error is a failed call answered with the API's JSON error format.
type Error struct {
	Status  int
	Code    string
	Message string
}

// Error describes the failed call.
func (e *Error) Error() string {
	return fmt.Sprintf("api: %d %s: %s", e.Status, e.Code, e.Message)
}

// Client talks to one fanind.
type Client struct {
	base  string
	token string
	hc    *http.Client
	gen   *gen.Client
}

// New returns a client for the API at baseURL. token is the owner token for command calls; hc may be nil.
func New(baseURL, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	c := &Client{base: strings.TrimSuffix(baseURL, "/"), token: token, hc: hc}
	c.gen = &gen.Client{Server: c.base + "/", Client: hc, RequestEditors: []gen.RequestEditorFn{c.authorize}}
	return c
}

// authorize adds the owner token to a request the generated client built.
func (c *Client) authorize(_ context.Context, req *http.Request) error {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return nil
}

// call runs a generated call for op ("GET /api/v1/health") and decodes its answer into out (nil to ignore it); a non-2xx
// answer is the API's error.
func call(op string, out any, do func() (*http.Response, error)) error {
	resp, err := do()
	if err != nil {
		return fmt.Errorf("api: %s: %w", op, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return readError(resp)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("api: decode answer of %s: %w", op, err)
	}
	return nil
}

// sendJSON encodes body and hands it to a generated WithBody call; the answer goes through call.
func sendJSON(op string, body, out any, send func(contentType string, body io.Reader) (*http.Response, error)) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("api: encode body of %s: %w", op, err)
	}
	return call(op, out, func() (*http.Response, error) { return send(contentJSON, bytes.NewReader(raw)) })
}

// contentJSON is the content type of every request body.
const contentJSON = "application/json"

// omitEmptyQuery drops the query parameters whose value is empty, so the daemon applies its default.
func omitEmptyQuery(_ context.Context, req *http.Request) error {
	q := req.URL.Query()
	for k, v := range q {
		if len(v) == 1 && v[0] == "" {
			q.Del(k)
		}
	}
	req.URL.RawQuery = q.Encode()
	return nil
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Health calls GET /api/v1/health.
func (c *Client) Health(ctx context.Context) (wire.Health, error) {
	var h wire.Health
	err := call("GET /api/v1/health", &h, func() (*http.Response, error) { return c.gen.GetHealth(ctx) })
	return h, err
}

// DeployMain calls GET /api/v1/deploy/main.
func (c *Client) DeployMain(ctx context.Context) (wire.DeployMain, error) {
	var d wire.DeployMain
	err := call("GET /api/v1/deploy/main", &d, func() (*http.Response, error) { return c.gen.GetDeployMain(ctx) })
	return d, err
}

// Snapshot calls GET /api/v1/snapshot.
func (c *Client) Snapshot(ctx context.Context) (wire.Snapshot, error) {
	var s wire.Snapshot
	err := call("GET /api/v1/snapshot", &s, func() (*http.Response, error) { return c.gen.GetSnapshot(ctx, nil) })
	return s, err
}

// Post sends a command: body (nil for none) as JSON with the owner token, and decodes a 2xx answer into out
// (nil to ignore it). Strands build their typed calls on it.
func (c *Client) Post(ctx context.Context, path string, body, out any) error {
	return c.do(ctx, http.MethodPost, path, body, out)
}

// contentTypeJSON is the media type of the API's bodies; as Accept it asks GET /tasks/{id}/events for its JSON page.
const contentTypeJSON = "application/json"

// queryProject is the query parameter that narrows a read to one project.
const queryProject = "project"

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("api: encode body of %s %s: %w", method, path, err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := c.request(ctx, method, path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", contentTypeJSON)
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("api: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return readError(resp)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("api: decode answer of %s %s: %w", method, path, err)
	}
	return nil
}

func (c *Client) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, fmt.Errorf("api: build %s %s: %w", method, path, err)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", contentTypeJSON)
	}
	return req, nil
}

func readError(resp *http.Response) error {
	var b wire.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&b); err != nil || b.Error.Code == "" {
		return &Error{Status: resp.StatusCode, Code: "unreadable",
			Message: "the answer has no JSON error body; check the URL points at fanind"}
	}
	return &Error{Status: resp.StatusCode, Code: b.Error.Code, Message: b.Error.Message}
}

// Events streams GET /api/v1/events after seq and calls fn for each event until ctx ends or fn fails. A replay longer
// than a page ends with a page event; Events then reopens the stream at its cursor. ready, when not nil, is called
// once, when the first stream is open. A cancelled ctx returns its error.
func (c *Client) Events(ctx context.Context, after int64, ready func(), fn func(wire.Event) error) error {
	for {
		next, err := c.eventPage(ctx, after, ready, fn)
		if err != nil || next == 0 {
			return err
		}
		after, ready = next, nil
	}
}

// eventPage reads one stream; next is the cursor of the following page, 0 when the stream ended without one.
func (c *Client) eventPage(ctx context.Context, after int64, ready func(), fn func(wire.Event) error) (next int64, err error) {
	const op = "GET /api/v1/events"
	cursor := int(after)
	resp, err := c.gen.GetEvents(ctx, &gen.GetEventsParams{After: &cursor})
	if err != nil {
		return 0, fmt.Errorf("api: %s?after=%d: %w", op, after, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return 0, readError(resp)
	}
	if ready != nil {
		ready()
	}
	sc := bufio.NewScanner(resp.Body)
	page, beat := false, false
	for sc.Scan() {
		line := sc.Text()
		if typ, ok := strings.CutPrefix(line, "event: "); ok {
			page, beat = typ == wire.EventPageType, typ == wire.HeartbeatType
			continue
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok || beat {
			continue
		}
		if page {
			var p wire.EventPage
			if err := json.Unmarshal([]byte(data), &p); err != nil {
				return 0, fmt.Errorf("api: decode page %q: %w", data, err)
			}
			return p.Next, nil
		}
		var ev wire.Event
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return 0, fmt.Errorf("api: decode event %q: %w", data, err)
		}
		if err := fn(ev); err != nil {
			return 0, err
		}
	}
	if err := sc.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			return 0, ctxErr
		}
		return 0, fmt.Errorf("api: read event stream: %w", err)
	}
	return 0, ctx.Err()
}
