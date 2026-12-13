package model

// MaxQueueBatchOps caps the ops of one queue batch; a chain block of a full queue fits well below it.
const MaxQueueBatchOps = 200

// QueueOp is one step of a queue batch on Task: a priority change, a move, or both (priority first). Ref names the
// other task of a before or after move (SCENARIOS OA-61).
type QueueOp struct {
	Task     TaskID
	Priority Priority
	Place    Placement
	Ref      TaskID
}

// QueueBatch is a list of ops on one project's queue applied in one store transaction. A Revision above 0 must equal
// the project's queue revision, else the batch is refused; an Undo carries the revision its batch left (OA-61).
type QueueBatch struct {
	Revision int64
	Ops      []QueueOp
}

// QueueBatchResult is the queue revision a batch left and the inverse batch that undoes it, guarded by that revision.
type QueueBatchResult struct {
	Revision int64
	Undo     QueueBatch
}
