package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/polandy/fanin/internal/api/wire"
)

// AddMilestone calls POST /api/v1/milestones: a planned milestone of req.Project (SCENARIOS MS-1).
func (c *Client) AddMilestone(ctx context.Context, req wire.MilestoneRequest) (wire.Milestone, error) {
	var m wire.Milestone
	err := c.Post(ctx, "/api/v1/milestones", req, &m)
	return m, err
}

// Milestones calls GET /api/v1/milestones for the milestones of project, or of every project when it is empty.
func (c *Client) Milestones(ctx context.Context, project string) (wire.Milestones, error) {
	path := "/api/v1/milestones"
	if project != "" {
		path += "?project=" + url.QueryEscape(project)
	}
	var ms wire.Milestones
	err := c.do(ctx, http.MethodGet, path, nil, &ms)
	return ms, err
}

// Milestone calls GET /api/v1/milestones/{id}: the milestone and its tasks.
func (c *Client) Milestone(ctx context.Context, id string) (wire.MilestoneDetail, error) {
	var d wire.MilestoneDetail
	err := c.do(ctx, http.MethodGet, "/api/v1/milestones/"+url.PathEscape(id), nil, &d)
	return d, err
}

// ProposeMilestone calls POST /api/v1/milestones/{id}/propose: the owner's start question (SCENARIOS MS-3).
func (c *Client) ProposeMilestone(ctx context.Context, id string) (wire.Ack, error) {
	var ack wire.Ack
	err := c.Post(ctx, "/api/v1/milestones/"+url.PathEscape(id)+"/propose", struct{}{}, &ack)
	return ack, err
}

// CloseMilestone calls POST /api/v1/milestones/{id}/close with the owner's reason (SCENARIOS MS-13).
func (c *Client) CloseMilestone(ctx context.Context, id, reason string) (wire.Ack, error) {
	var ack wire.Ack
	err := c.Post(ctx, "/api/v1/milestones/"+url.PathEscape(id)+"/close", wire.ReasonRequest{Reason: reason}, &ack)
	return ack, err
}

// MoveTask calls POST /api/v1/tasks/{id}/milestone: moves the task and sets its size (SCENARIOS MS-4, MS-12).
func (c *Client) MoveTask(ctx context.Context, task string, req wire.TaskMilestoneRequest) (wire.Ack, error) {
	var ack wire.Ack
	err := c.Post(ctx, "/api/v1/tasks/"+url.PathEscape(task)+"/milestone", req, &ack)
	return ack, err
}
