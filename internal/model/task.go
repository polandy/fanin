// Package model holds fanin's domain types: tasks, runs, events, worker results, gate verdicts, holds and owner
// questions, plus the state machines that guard task and run transitions. See docs/dev/spec/model.md.
package model

import "time"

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

// Priority ranks ready tasks for dispatch; a high task starts before a normal one (see SCENARIOS CH-6).
type Priority string

// Task priorities.
const (
	PriorityHigh   Priority = "high"
	PriorityNormal Priority = "normal"
)

// AllPriorities lists every Priority.
var AllPriorities = []Priority{PriorityHigh, PriorityNormal}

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
	// After lists the tasks that must be done before this one is dispatched; a failed or canceled one stands for
	// the end of its superseded_by chain (see SCENARIOS CH-17).
	After []TaskID
	// SupersededBy names the task that replaces this failed or canceled one; empty when none does (OA-48).
	SupersededBy TaskID
	// WorkerKind is the worker kind the owner asked for; empty means the project's.
	WorkerKind string
	// AllowedPaths is the task's file scope for fanin/scope; empty means no scope (see SCENARIOS SC-1).
	AllowedPaths []string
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
}

// ExpediteDetail starts the task_expedited detail; the owner's reason follows (SCENARIOS OA-32).
const ExpediteDetail = "expedited by the owner: "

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
