package ownermcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ToolQueueBatch changes priorities and moves tasks of one project's queue in one transaction (SCENARIOS OA-60).
const ToolQueueBatch = "fanin_queue_batch"

// QueueOpInput is one op of fanin_queue_batch.
type QueueOpInput struct {
	Task     string `json:"task" jsonschema:"task id of a queued or paused task of the project"`
	Priority string `json:"priority,omitempty" jsonschema:"high or normal; empty keeps it"`
	Place    string `json:"place,omitempty" jsonschema:"before, after, top or bottom; empty does not move"`
	Ref      string `json:"ref,omitempty" jsonschema:"the other task of a before or after move"`
}

// QueueBatchInput is the input of fanin_queue_batch.
type QueueBatchInput struct {
	Project  string         `json:"project" jsonschema:"project name from the config"`
	Ops      []QueueOpInput `json:"ops" jsonschema:"applied in order, all or none; a chain moves as one block: its head first, then each kid after the one before"`
	Revision int64          `json:"revision,omitempty" jsonschema:"queue revision the batch was made for; pass the undo's to refuse it when the queue changed since"`
}

// addQueueBatch adds fanin_queue_batch to srv and returns srv.
func addQueueBatch(srv *mcp.Server, s *server) *mcp.Server {
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name: ToolQueueBatch,
		Description: "Change priorities and move several queued tasks of one project in one transaction, all or none. " +
			"Answers with the queue revision and the undo batch: send that undo as is to take the change back; it is " +
			"refused when the queue changed meanwhile.",
	}, "Reorder a project's queue", false, false), s.queueBatch)
	return srv
}

func (s *server) queueBatch(ctx context.Context, _ *mcp.CallToolRequest, in QueueBatchInput) (*mcp.CallToolResult, any,
	error) {
	if in.Project == "" || len(in.Ops) == 0 {
		return failText("%s needs project and ops; pass both", ToolQueueBatch), nil, nil
	}
	req := wire.QueueBatchRequest{Revision: in.Revision, Ops: make([]wire.QueueOp, len(in.Ops))}
	for i, op := range in.Ops {
		req.Ops[i] = wire.QueueOp(op)
	}
	res, err := s.c.QueueBatch(ctx, in.Project, req)
	if err != nil {
		return s.fail(ToolQueueBatch+" "+in.Project, err), nil, nil
	}
	return jsonResult(ToolQueueBatch, res)
}
