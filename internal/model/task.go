// Package model holds fanin's domain types: tasks, runs, events, worker results, gate verdicts, holds and owner
// questions, plus the state machines that guard task and run transitions. See docs/dev/spec/model.md.
package model

import (
	"cmp"
	"slices"
	"time"
)

// LabelVerifyInit marks the setup task of `fanin verify init`: its run gets create-verify-skill provisioned.
const LabelVerifyInit = "verify-init"

// LabelVerifyMaintain marks a maintenance task of a verify skill: its run gets maintain-verify-skill provisioned.
const LabelVerifyMaintain = "verify-maintain"

// TaskID identifies a task across the store, logs and the API.
type TaskID string

// Shape says how a task ends.
type Shape string

// The task shapes.
const (
	ShapePR       Shape = "pr"
	ShapeAnalysis Shape = "analysis"
	ShapeDecision Shape = "decision"
	// ShapePlan ends in an approved plan whose tasks are queued (see SCENARIOS PL-1).
	ShapePlan Shape = "plan"
)

// AllShapes lists every Shape.
var AllShapes = []Shape{ShapePR, ShapeAnalysis, ShapeDecision, ShapePlan}

// ParseShape reads a stored shape; an unknown value is ErrUnknownValue.
func ParseShape(s string) (Shape, error) { return parse("shape", s, AllShapes) }

// Priority ranks ready tasks for dispatch: high before normal before low (see SCENARIOS CH-6, CH-42).
type Priority string

// Task priorities.
const (
	PriorityHigh   Priority = "high"
	PriorityNormal Priority = "normal"
	PriorityLow    Priority = "low"
)

// AllPriorities lists every Priority, the first dispatched first.
var AllPriorities = []Priority{PriorityHigh, PriorityNormal, PriorityLow}

// PriorityOrder is the dispatch order of p: 0 for the first priority; an unknown one sorts last.
func PriorityOrder(p Priority) int {
	if i := slices.Index(AllPriorities, p); i >= 0 {
		return i
	}
	return len(AllPriorities)
}

// RankGap is the spacing of task ranks within a project; a move takes the midpoint of a gap (SCENARIOS CH-42).
const RankGap int64 = 1024

// Placement says where the owner moves a task in its project's queue (SCENARIOS OA-55).
type Placement string

// Placements of a task move.
const (
	PlaceBefore Placement = "before"
	PlaceAfter  Placement = "after"
	PlaceTop    Placement = "top"
	PlaceBottom Placement = "bottom"
	// PlaceRankTop and PlaceRankAfter set the rank only, never the lane; a batch undo needs them (OA-61).
	PlaceRankTop   Placement = "rank-top"
	PlaceRankAfter Placement = "rank-after"
)

// AllPlacements lists every Placement.
var AllPlacements = []Placement{PlaceBefore, PlaceAfter, PlaceTop, PlaceBottom, PlaceRankTop, PlaceRankAfter}

// MovePlacements lists the placements of a direct move.
var MovePlacements = AllPlacements[:4]

// ParsePlacement reads a placement; an unknown value is ErrUnknownValue.
func ParsePlacement(s string) (Placement, error) { return parse("placement", s, AllPlacements) }

// NeedsRef is true for a placement relative to another task.
func (p Placement) NeedsRef() bool { return p == PlaceBefore || p == PlaceAfter || p == PlaceRankAfter }

// RankOnly returns the plain placement of a rank-only one; false for any other.
func (p Placement) RankOnly() (Placement, bool) {
	switch p {
	case PlaceRankTop:
		return PlaceTop, true
	case PlaceRankAfter:
		return PlaceAfter, true
	}
	return p, false
}

// CompareRank orders two tasks by rank, ties by task ID, so duplicate ranks stay deterministic.
func CompareRank(a, b Task) int {
	return cmp.Or(cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.ID, b.ID))
}

// CompareHead orders two ready tasks by the keys the scheduler applies first: priority, a task that continues an
// open PR, milestone work, an owner task (SCENARIOS CH-6, CH-7, MS-4, CH-42).
func CompareHead(a, b Task) int {
	return cmp.Or(cmp.Compare(PriorityOrder(a.Priority), PriorityOrder(b.Priority)),
		cmp.Compare(boolInt(b.PR != 0), boolInt(a.PR != 0)),
		cmp.Compare(boolInt(b.Milestone != ""), boolInt(a.Milestone != "")),
		cmp.Compare(boolInt(b.OwnerTask), boolInt(a.OwnerTask)))
}

// CompareLane orders two fix-lane tasks by their place in the lane's queue; any other pair ties (CH-21).
func CompareLane(a, b Task) int {
	if a.FixLaneSeq == 0 || b.FixLaneSeq == 0 {
		return 0
	}
	return cmp.Compare(a.FixLaneSeq, b.FixLaneSeq)
}

// CompareQueue orders two ready tasks as the scheduler dispatches them, except that it cannot see the overlap with
// an active PR, which the scheduler ranks between CompareHead and CompareLane: CompareHead, CompareLane, CompareRank
// (SCENARIOS CH-42).
func CompareQueue(a, b Task) int {
	return cmp.Or(CompareHead(a, b), CompareLane(a, b), CompareRank(a, b))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ParsePriority reads a stored priority; an unknown value is ErrUnknownValue.
func ParsePriority(s string) (Priority, error) { return parse("priority", s, AllPriorities) }

// TaskState is fanin's orchestration state of a task (Symphony §7.1 plus fanin's gate, merge and owner states).
type TaskState string

// The task states.
const (
	TaskBacklog    TaskState = "backlog"
	TaskQueued     TaskState = "queued"
	TaskRunning    TaskState = "running"
	TaskGating     TaskState = "gating"
	TaskPostMerge  TaskState = "post_merge"
	TaskNeedsOwner TaskState = "needs_owner"
	TaskPaused     TaskState = "paused"
	TaskDone       TaskState = "done"
	TaskFailed     TaskState = "failed"
	TaskCanceled   TaskState = "canceled"
)

// AllTaskStates lists every TaskState.
var AllTaskStates = []TaskState{
	TaskBacklog, TaskQueued, TaskRunning, TaskGating, TaskPostMerge, TaskNeedsOwner, TaskPaused, TaskDone, TaskFailed,
	TaskCanceled,
}

// ParseTaskState reads a stored task state; an unknown value is ErrUnknownValue.
func ParseTaskState(s string) (TaskState, error) { return parse("task state", s, AllTaskStates) }

// FirstRevision is the revision of a new task; every write of its row adds one (see SCENARIOS OA-10).
const FirstRevision int64 = 1

// Task is one unit of work of a project; it ends as a PR, a report or an owner decision.
type Task struct {
	ID      TaskID
	Project string
	Title   string
	Prompt  string
	Shape   Shape
	State   TaskState
	// OwnerTask marks a task the owner named; its project loop ends after its first merge (see SCENARIOS PK-6).
	OwnerTask bool
	// Priority ranks the task among the ready ones; the store reads an unset one as normal.
	Priority Priority
	// Rank orders the tasks of one project within a priority; the store sets it and a move changes it (CH-42).
	Rank int64
	// After lists the tasks that must be done before this one is dispatched; a failed or canceled one stands for
	// the end of its superseded_by chain (see SCENARIOS CH-17).
	After []TaskID
	// AfterVerified lists the tasks of After whose edge also needs a passed post-merge hook (SCENARIOS CH-64).
	AfterVerified []TaskID
	// AfterStarted lists the tasks of After that only have to start; the store drops such a wait once it is met (CH-95).
	AfterStarted []TaskID
	// SupersededBy names the task that replaces this failed or canceled one; empty when none does (OA-48).
	SupersededBy TaskID
	// WorkerKind is the worker kind the owner asked for; empty means the project's.
	WorkerKind string
	// AllowedPaths is the task's file scope for fanin/scope; empty means no scope (see SCENARIOS SC-1).
	AllowedPaths []string
	// Lane is the task's lane in a serial_parallel lanes project: the owner's, else the one intake derived from its
	// allowed_paths; empty elsewhere (SCENARIOS CH-64, CH-65).
	Lane string
	// Host is the host the task runs on, kept from its first run until its worktree there is removed; empty is not
	// chosen yet (SCENARIOS LD-14).
	Host string
	// Branch is the pushed branch the task continues instead of a new one; PR is its open PR, 0 when not named
	// (see SCENARIOS SP-17, GH-15).
	Branch       string
	PR           int
	OwnerModel   string
	ProjectModel string
	PickedModel  string
	// Labels are the task's labels for the model rules of its project (see SCENARIOS MC-1).
	Labels []string
	// Upgrade is the explicit flag that asks for the project's upgrade model.
	Upgrade bool
	// FixLane marks a task that fixes a red another PR waits on; it passes the PR limits and max_parallel (CH-8).
	FixLane bool
	// FixLaneSeq is the task's place in the fix lane's queue, set once when it joins; 0 outside the lane (CH-21).
	FixLaneSeq int64
	// DuplicateOf names the open lane task whose red cause this task shares; it stays queued behind it (CH-39).
	DuplicateOf TaskID
	// ChosenModel is the worker model the model rules chose and ModelRule the rule that did; empty until the
	// first run starts (see SCENARIOS MC-5).
	ChosenModel string
	ModelRule   string
	// Milestone is the milestone the task belongs to; empty outside one (see SCENARIOS MS-4).
	Milestone MilestoneID
	// Size is the task's size class for the milestone forecast; empty weighs as M (see SCENARIOS MS-12).
	Size Size
	// Revision counts the writes of the task row; a write names the revision it read (see SCENARIOS OA-10).
	Revision  int64
	CreatedAt time.Time
	UpdatedAt time.Time
	// StateSince is when the task entered its current state; only a state change moves it (see SCENARIOS OB-37).
	StateSince time.Time
	// Warnings are the thin-task findings intake recorded when it queued the task (SCENARIOS IN-14).
	Warnings []IntakeWarning
	// FoundBy names who found the defect the task fixes; empty when unknown (SCENARIOS SF-100).
	FoundBy FoundBy
}

// ExpediteDetail starts the task_expedited detail; the owner's reason follows (SCENARIOS OA-32).
const ExpediteDetail = "expedited by the owner: "

// AttrStartNow marks a task_expedited with the owner's start now; its value is AttrTrue (SCENARIOS OA-95).
const AttrStartNow = "start_now"

// ExpediteNowSuffix ends the task_expedited detail of an expedite with start now (SCENARIOS OA-95).
const ExpediteNowSuffix = " (start now)"

// ExpediteOpts are the owner's choices on an expedite: Force enters the fix lane although an open lane task fixes the
// same cause (CH-39); Now starts the task at the next dispatch pass, ahead of every queued task (OA-95, CH-63).
type ExpediteOpts struct {
	Force bool
	Now   bool
}

// Model returns the worker model: the chosen one once a run started, else the owner's, the project's, then the
// picked one (see SCENARIOS PK-5, MC-5).
func (t Task) Model() string {
	if t.ChosenModel != "" {
		return t.ChosenModel
	}
	for _, m := range []string{t.OwnerModel, t.ProjectModel, t.PickedModel} {
		if m != "" {
			return m
		}
	}
	return ""
}

// IntakeWarning is one thin-task finding: a stable Code and a Message that names the fix (SCENARIOS IN-14).
type IntakeWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
