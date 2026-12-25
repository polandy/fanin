package api

import (
	"context"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// NoteOwner is an Owner that hands a note to a task's next run (SCENARIOS OA-100, OA-101).
type NoteOwner interface {
	AnswerNote(ctx context.Context, task model.TaskID, raw, text string, note *string, ref owner.Ref) (owner.Delivery, error)
	ResumeTaskNote(ctx context.Context, task model.TaskID, reason string, note *string) error
}

// Owner is the owner channel the command endpoints call (internal/owner).
type Owner interface {
	AnswerText(ctx context.Context, task model.TaskID, raw, text string, ref owner.Ref) (owner.Delivery, error)
	Go(ctx context.Context, task model.TaskID) error
	RequestGo(ctx context.Context, task model.TaskID, ask model.ConfirmAsk) (model.Confirmation, error)
	RequestCancel(ctx context.Context, task, replacement model.TaskID, reason string, cascade bool,
		ask model.ConfirmAsk) (model.Confirmation, error)
	Confirmations(ctx context.Context, status model.ConfirmStatus) ([]model.Confirmation, error)
	Approve(ctx context.Context, id string, by model.ConfirmBy) error
	Deny(ctx context.Context, id string) error
	LiftHold(ctx context.Context, id string) error
	SetCIHoldFix(ctx context.Context, id string, fix model.TaskID) error
	AddCIHold(ctx context.Context, project string, fix model.TaskID, reason string) (string, error)
	AddCIHoldScoped(ctx context.Context, project string, fix model.TaskID, reason, scope string, prs []int) (string, error)
	AddReleaseHold(ctx context.Context, project string, pr int, reason string) (string, error)
	Pause(ctx context.Context, project string) (bool, error)
	PauseFor(ctx context.Context, project string, span time.Duration) (bool, error)
	DeployDrain(ctx context.Context, span time.Duration) (store.DeployDrain, error)
	Resume(ctx context.Context, project string) error
	Cancel(ctx context.Context, task, replacement model.TaskID, reason string) error
	CancelWith(ctx context.Context, task, replacement model.TaskID, reason string, cascade bool) error
	Supersede(ctx context.Context, task, by model.TaskID, reason string) error
	ResumeTask(ctx context.Context, task model.TaskID, reason string) error
	ReleaseTask(ctx context.Context, task, drop model.TaskID, reason string) error
	SetPriority(ctx context.Context, task model.TaskID, p model.Priority) error
	// SetLane re-tags a queued task into a lane of its project (SCENARIOS CH-66).
	SetLane(ctx context.Context, task model.TaskID, lane string) error
	MoveTask(ctx context.Context, task model.TaskID, place model.Placement, ref model.TaskID) error
	QueueBatch(ctx context.Context, project string, b model.QueueBatch) (model.QueueBatchResult, error)
	ExpediteMatched(ctx context.Context, task model.TaskID, reason string, opts model.ExpediteOpts) (model.FixMatch, error)
	WidenScope(ctx context.Context, task model.TaskID, globs []string, reason string) error
	Drop(ctx context.Context, task model.TaskID, reason string) error
	Promote(ctx context.Context, task model.TaskID, reason string) error
}
