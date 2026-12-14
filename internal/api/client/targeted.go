package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
)

// getQuery calls GET path with the non-empty values of v as the query and decodes the answer into out.
func (c *Client) getQuery(ctx context.Context, path string, v url.Values, out any) error {
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	return c.do(ctx, http.MethodGet, path, nil, out)
}

// setIf sets key to val unless val is empty.
func setIf(v url.Values, key, val string) {
	if val != "" {
		v.Set(key, val)
	}
}

// TaskRuns calls GET /api/v1/tasks/{id}/runs (SCENARIOS AC-24).
func (c *Client) TaskRuns(ctx context.Context, task string) (wire.Runs, error) {
	var out wire.Runs
	err := c.getQuery(ctx, "/api/v1/tasks/"+url.PathEscape(task)+"/runs", nil, &out)
	return out, err
}

// Run calls GET /api/v1/runs/{id} (SCENARIOS AC-25).
func (c *Client) Run(ctx context.Context, id string) (wire.Run, error) {
	var out wire.Run
	err := c.getQuery(ctx, "/api/v1/runs/"+url.PathEscape(id), nil, &out)
	return out, err
}

// TaskEventsAfter calls GET /api/v1/tasks/{id}/events as JSON for the events above seq; a zero limit asks for the
// server's default (SCENARIOS AC-26).
func (c *Client) TaskEventsAfter(ctx context.Context, task string, after int64, limit int) (wire.TaskEvents, error) {
	v := url.Values{"after": {strconv.FormatInt(after, 10)}}
	pageQuery(v, limit, "")
	var out wire.TaskEvents
	err := c.getQuery(ctx, "/api/v1/tasks/"+url.PathEscape(task)+"/events", v, &out)
	return out, err
}

// OpenTasksQuery narrows GET /api/v1/tasks; every field is optional.
type OpenTasksQuery struct {
	Project string
	Status  string
	Limit   int
}

// OpenTasks calls GET /api/v1/tasks with the filters of q (SCENARIOS AC-27).
func (c *Client) OpenTasks(ctx context.Context, q OpenTasksQuery) (wire.Tasks, error) {
	v := url.Values{}
	setIf(v, queryProject, q.Project)
	setIf(v, "status", q.Status)
	pageQuery(v, q.Limit, "")
	var out wire.Tasks
	err := c.getQuery(ctx, "/api/v1/tasks", v, &out)
	return out, err
}

// QuestionsFor calls GET /api/v1/questions narrowed by project and task; empty does not narrow (SCENARIOS AC-28).
func (c *Client) QuestionsFor(ctx context.Context, project, task string) (wire.Questions, error) {
	v := url.Values{}
	setIf(v, queryProject, project)
	setIf(v, "task", task)
	var out wire.Questions
	err := c.getQuery(ctx, "/api/v1/questions", v, &out)
	return out, err
}

// EventLogQuery narrows GET /api/v1/events/log; every field is optional.
type EventLogQuery struct {
	After   string
	Type    string
	Task    string
	Project string
	Limit   int
}

// EventLog calls GET /api/v1/events/log (SCENARIOS AC-29); pass a page's NextCursor as After for the next one.
func (c *Client) EventLog(ctx context.Context, q EventLogQuery) (wire.EventLog, error) {
	v := url.Values{}
	setIf(v, "after", q.After)
	setIf(v, "type", q.Type)
	setIf(v, "task", q.Task)
	setIf(v, queryProject, q.Project)
	pageQuery(v, q.Limit, "")
	var out wire.EventLog
	err := c.getQuery(ctx, "/api/v1/events/log", v, &out)
	return out, err
}
