package store

import (
	"context"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// ReadPoolConns is how many connections the read pool of Store.Reader opens at most.
const ReadPoolConns = 4

// Reader holds the reads the API serves; Store.Reader answers one on the read-only pool (SCENARIOS SQ-37).
type Reader interface {
	OpenTasks(ctx context.Context) ([]model.Task, error)
	// LaneOccupantsByProject returns the recorded occupants of lane, by project (SCENARIOS FX-4).
	LaneOccupantsByProject(ctx context.Context, lane string) (map[string][]model.TaskID, error)
	// StartNowTasks returns the tasks of project ("" for all) the owner starts now (SCENARIOS CH-63).
	StartNowTasks(ctx context.Context, project string) (map[model.TaskID]bool, error)
	// EndedTasks returns a page of the tasks in an ended state, newest first (SCENARIOS AC-13).
	EndedTasks(ctx context.Context, q EndedTasksQuery) ([]model.Task, error)
	// LastTaskEvents returns the newest limit events of a task, in append order (SCENARIOS AC-14).
	LastTaskEvents(ctx context.Context, task model.TaskID, limit int) ([]model.Event, error)
	// TaskEventsOfType returns every event of one type of a task, in append order.
	TaskEventsOfType(ctx context.Context, task model.TaskID, typ model.EventType) ([]model.Event, error)
	// Task reads one task in any state; a missing one is ErrNotFound.
	Task(ctx context.Context, id model.TaskID) (model.Task, error)
	// Milestone reads one milestone; a missing one is ErrNotFound.
	Milestone(ctx context.Context, id model.MilestoneID) (model.Milestone, error)
	// TaskRef reads task id, or its tombstone once it is archived.
	TaskRef(ctx context.Context, id model.TaskID) (model.Task, error)
	Runs(ctx context.Context, task model.TaskID) ([]model.Run, error)
	// Run reads one run; a missing one is ErrNotFound.
	Run(ctx context.Context, id model.RunID) (model.Run, error)
	OpenQuestions(ctx context.Context) ([]model.OwnerQuestion, error)
	// Confirmations lists the go and cancel confirmations with a status, newest first.
	Confirmations(ctx context.Context, status model.ConfirmStatus) ([]model.Confirmation, error)
	// ConfirmationByID reads one confirmation as stored; a missing one is ErrNotFound.
	ConfirmationByID(ctx context.Context, id string) (model.Confirmation, error)
	// OwnerActEvents returns the events of types that an owner actor appended below before, newest first (UT-14).
	OwnerActEvents(ctx context.Context, types []model.EventType, before int64, limit int) ([]model.Event, error)
	// ShownConfirmations lists the pending confirmations at now and the recently expired ones (SCENARIOS UT-2).
	ShownConfirmations(ctx context.Context, now time.Time) ([]model.Confirmation, error)
	// Question reads one owner question, open or closed; a missing one is ErrNotFound.
	Question(ctx context.Context, id string) (model.OwnerQuestion, error)
	// TaskQuestions returns every question of a task, open or answered, oldest first.
	TaskQuestions(ctx context.Context, task model.TaskID) ([]model.OwnerQuestion, error)
	// TaskFile reads the result file of a task; a task without one is ErrNotFound.
	TaskFile(ctx context.Context, id model.TaskID) (model.TaskFile, error)
	// TaskAttachments lists the attachments of a task by name, without bodies.
	TaskAttachments(ctx context.Context, id model.TaskID) ([]model.TaskAttachment, error)
	// TaskAttachment reads one attachment of a task; a missing one is ErrNotFound.
	TaskAttachment(ctx context.Context, id model.TaskID, name string) (model.TaskAttachment, error)
	// DoneSince returns the newest limit done tasks finished since, oldest first, and how many done ones it leaves out.
	DoneSince(ctx context.Context, since time.Time, limit int) ([]model.Task, int, error)
	// DoneIDsOf returns the tasks of ids that are done, in one read.
	DoneIDsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]bool, error)
	// LatestVerdictsOf returns the newest gate verdict event of each task of ids in one read; a task without one is absent.
	LatestVerdictsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.Event, error)
	// LatestEventsOf returns the newest event of type typ of each task of ids in one read; a task without one is absent.
	LatestEventsOf(ctx context.Context, typ model.EventType, ids []model.TaskID) (map[model.TaskID]model.Event, error)
	// CurrentDeployWait returns the deploy_waiting event the self-deploy is in now; none is ErrNotFound (SCENARIOS DP-32).
	CurrentDeployWait(ctx context.Context) (model.Event, error)
	// SuspectWaitsOf returns the tests whose fix each task of ids waits on in one read; a task without one is absent.
	SuspectWaitsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]string, error)
	// GateRecordsOf returns the gate record of each task of ids in one read; a task without one is absent (GH-84).
	GateRecordsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.GateRecord, error)
	// MergeTurns returns the merge lines of every project by project and position (SCENARIOS MG-48).
	MergeTurns(ctx context.Context) ([]model.MergeTurn, error)
	// CIGreenSpans returns the CI times of the newest green heads of a project, at most limit (SCENARIOS GH-90).
	CIGreenSpans(ctx context.Context, project string, limit int) ([]time.Duration, error)
	// VerifyRunsByProject returns the newest verify runs of a project, at most limit.
	VerifyRunsByProject(ctx context.Context, project string, limit int) ([]model.VerifyRun, error)
	// VerifyRunsByTask returns the newest verify runs of a task, at most limit.
	VerifyRunsByTask(ctx context.Context, task model.TaskID, limit int) ([]model.VerifyRun, error)
	// VerifyRunsByFeature returns the newest verify runs of a project that report feature, at most limit.
	VerifyRunsByFeature(ctx context.Context, project, feature string, limit int) ([]model.VerifyRun, error)
	// VerifyRunsByRun returns the rows of one run, newest first, at most limit.
	VerifyRunsByRun(ctx context.Context, run model.RunID, limit int) ([]model.VerifyRun, error)
	AllHolds(ctx context.Context) ([]model.Hold, error)
	Locks(ctx context.Context) ([]model.Lock, error)
	LatestEvents(ctx context.Context) ([]model.Event, error)
	Events(ctx context.Context, task model.TaskID) ([]model.Event, error)
	// TaskEdits reads the edits of a never-started task, oldest first (SCENARIOS IN-7).
	TaskEdits(ctx context.Context, task model.TaskID) ([]model.TaskEdit, error)
	// RunProgress reads the progress record of a run; ok is false when it has none (SCENARIOS OB-15).
	RunProgress(ctx context.Context, id model.RunID) (RunProgress, bool, error)
	// NudgeCounts counts the worker_nudged events of each run of task by nudge template.
	NudgeCounts(ctx context.Context, task model.TaskID) (map[model.RunID]map[string]int, error)
	// TokenTotals sums the token ledger per project, task shape, model and phase.
	TokenTotals(ctx context.Context) ([]model.TokenTotal, error)
	// TaskTokens returns the newest tasks' tokens per model with their quality record, at most limit of them.
	TaskTokens(ctx context.Context, limit int) ([]model.TaskTokens, error)
	// Pauses lists the projects with a pause requested or in force, with their start and deadline (SCENARIOS UI-6, FP-16).
	Pauses(ctx context.Context) ([]Pause, error)
	// Leases returns the daemon-owned activities in flight, oldest first (SCENARIOS DP-6).
	Leases(ctx context.Context) ([]Lease, error)
	// ArmedTimers returns every armed timer by due time (SCENARIOS BR-12).
	ArmedTimers(ctx context.Context) ([]Timer, error)
	// DeployDrain reads the deploy drain; on is false when none holds (SCENARIOS DP-19).
	DeployDrain(ctx context.Context) (d DeployDrain, on bool, err error)
	// RunsOf reads the runs of all the tasks by number in one read; a task without runs is absent.
	RunsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]model.Run, error)
	// NudgeCountsOf is NudgeCounts for all the tasks in one read, keyed by run.
	NudgeCountsOf(ctx context.Context, ids []model.TaskID) (map[model.RunID]map[string]int, error)
	EventsAfter(ctx context.Context, seq int64, limit int) ([]model.Event, error)
	// EventsFiltered is EventsAfter narrowed by type, task and project (SCENARIOS AC-34).
	EventsFiltered(ctx context.Context, q EventsQuery) ([]model.Event, error)
	// PrunedEvents is the retention prune mark of a task; ok is false when none of its events was pruned (OB-39).
	PrunedEvents(ctx context.Context, task model.TaskID) (PrunedMark, bool, error)
	// TaskEventsAfter is EventsAfter for the events of one task.
	TaskEventsAfter(ctx context.Context, task model.TaskID, seq int64, limit int) ([]model.Event, error)
	LastEventSeq(ctx context.Context) (int64, error)
	// Changed returns a channel closed after the next committed change.
	Changed() <-chan struct{}
	// WriteCount counts the store's committed writes; it moves on every change, with or without an event.
	WriteCount() uint64
}

// readView is a Reader whose reads run on the read pool and whose Changed follows the write store's commits; it
// embeds the interface, not the Store, so it has no write method.
type readView struct {
	Reader
	writes *Store
}

// Changed returns a channel closed after the write store's next committed change.
func (v readView) Changed() <-chan struct{} { return v.writes.Changed() }

// WriteCount counts the write store's committed writes.
func (v readView) WriteCount() uint64 { return v.writes.WriteCount() }

// Reader returns the store's reads on its read-only pool; a read-only store reads on its own connections.
func (s *Store) Reader() Reader {
	if s.reads == nil {
		return readView{Reader: s, writes: s}
	}
	return readView{Reader: s.reads, writes: s}
}
