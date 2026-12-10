package client

import (
	"context"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/gen"
	"github.com/polandy/fanin/internal/api/wire"
)

// AddMilestone calls POST /api/v1/milestones: a planned milestone of req.Project (SCENARIOS MS-1).
func (c *Client) AddMilestone(ctx context.Context, req wire.MilestoneRequest) (wire.Milestone, error) {
	var m wire.Milestone
	err := sendJSON("POST /api/v1/milestones", req, &m, func(ct string, b io.Reader) (*http.Response, error) {
		return c.gen.PostMilestonesWithBody(ctx, ct, b)
	})
	return m, err
}

// Milestones calls GET /api/v1/milestones for the milestones of project, or of every project when it is empty.
func (c *Client) Milestones(ctx context.Context, project string) (wire.Milestones, error) {
	var ms wire.Milestones
	err := call("GET /api/v1/milestones", &ms, func() (*http.Response, error) {
		return c.gen.GetMilestones(ctx, &gen.GetMilestonesParams{Project: strPtr(project)})
	})
	return ms, err
}

// Milestone calls GET /api/v1/milestones/{id}: the milestone and its tasks.
func (c *Client) Milestone(ctx context.Context, id string) (wire.MilestoneDetail, error) {
	var d wire.MilestoneDetail
	err := call("GET /api/v1/milestones/{id}", &d, func() (*http.Response, error) { return c.gen.GetMilestonesId(ctx, id) })
	return d, err
}

// ProposeMilestone calls POST /api/v1/milestones/{id}/propose: the owner's start question (SCENARIOS MS-3).
func (c *Client) ProposeMilestone(ctx context.Context, id string) (wire.Ack, error) {
	var ack wire.Ack
	err := sendJSON("POST /api/v1/milestones/{id}/propose", struct{}{}, &ack, func(ct string, b io.Reader) (*http.Response, error) {
		return c.gen.PostMilestonesIdProposeWithBody(ctx, id, ct, b)
	})
	return ack, err
}

// CloseMilestone calls POST /api/v1/milestones/{id}/close with the owner's reason (SCENARIOS MS-13).
func (c *Client) CloseMilestone(ctx context.Context, id, reason string) (wire.Ack, error) {
	var ack wire.Ack
	err := sendJSON("POST /api/v1/milestones/{id}/close", wire.ReasonRequest{Reason: reason}, &ack,
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostMilestonesIdCloseWithBody(ctx, id, ct, b)
		})
	return ack, err
}

// MoveTask calls POST /api/v1/tasks/{id}/milestone: moves the task and sets its size (SCENARIOS MS-4, MS-12).
func (c *Client) MoveTask(ctx context.Context, task string, req wire.TaskMilestoneRequest) (wire.Ack, error) {
	var ack wire.Ack
	err := sendJSON("POST /api/v1/tasks/{id}/milestone", req, &ack, func(ct string, b io.Reader) (*http.Response, error) {
		return c.gen.PostTasksIdMilestoneWithBody(ctx, task, ct, b)
	})
	return ack, err
}
