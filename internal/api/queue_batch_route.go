package api

import (
	"encoding/json"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

const shapeQueueBatch = `{"revision": <n, optional>, "ops": [{"task": "<id>", "priority": "high|normal|low", ` +
	`"place": "before|after|top|bottom", "ref": "<task id>"}]}`

func init() { RegisterBuiltin(registerQueueBatch) }

// registerQueueBatch adds POST /api/v1/projects/{p}/queue/batch (SCENARIOS OA-61).
func registerQueueBatch(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/projects/{p}/queue/batch", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Owner == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the owner channel; build api.Config with Owner")
				return
			}
			res, err := queueBatch(s, r)
			if err != nil {
				writeOwnerError(s, w, r, err)
				return
			}
			WriteJSON(w, http.StatusOK, res)
		})
	}})
}

func queueBatch(s *Server, r *http.Request) (wire.QueueBatchResult, error) {
	p, err := s.project(r)
	if err != nil {
		return wire.QueueBatchResult{}, err
	}
	var req wire.QueueBatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.QueueBatchResult{}, &bodyError{shape: shapeQueueBatch, err: err}
	}
	b := model.QueueBatch{Revision: req.Revision, Ops: make([]model.QueueOp, len(req.Ops))}
	for i, op := range req.Ops {
		b.Ops[i] = model.QueueOp{Task: model.TaskID(op.Task), Priority: model.Priority(op.Priority),
			Place: model.Placement(op.Place), Ref: model.TaskID(op.Ref)}
	}
	res, err := s.cfg.Owner.QueueBatch(r.Context(), p, b)
	if err != nil {
		return wire.QueueBatchResult{}, err
	}
	return wire.QueueBatchResult{Status: wire.StatusOK, Revision: res.Revision, Undo: queueBatchDTO(res.Undo)}, nil
}

func queueBatchDTO(b model.QueueBatch) wire.QueueBatchRequest {
	out := wire.QueueBatchRequest{Revision: b.Revision, Ops: make([]wire.QueueOp, len(b.Ops))}
	for i, op := range b.Ops {
		out.Ops[i] = wire.QueueOp{Task: string(op.Task), Priority: string(op.Priority), Place: string(op.Place),
			Ref: string(op.Ref)}
	}
	return out
}
