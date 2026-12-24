package model

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// ForeignTask is what a wait reads about an after task of another project (SCENARIOS XP-10).
type ForeignTask struct {
	Project string
	State   TaskState
	// Hook is the post-merge hook outcome of a done task that is waited for at the verified level.
	Hook HookOutcome
	// ProjectPaused is true while Project is paused; PausedUntil is when the pause ends by itself, zero for never.
	ProjectPaused bool
	PausedUntil   time.Time
	// MergesStopped is true while a hold of Project stops the merge of the task.
	MergesStopped bool
	// Asks is true while the task has an open owner question.
	Asks bool
	// WaitsFor is the first open after task of a queued task; WaitsForProject names its project when it is another one.
	WaitsFor        TaskID
	WaitsForProject string
	// Backlog is true for a task the owner has not queued yet.
	Backlog bool
}

// foreignWaiting is the wait of path's first task on task id of another project, the last one of path.
func foreignWaiting(id TaskID, f ForeignTask, path []TaskID) Waiting {
	if f.State == TaskQueued && f.WaitsFor != "" {
		if circle, ok := circleTo(path, f.WaitsFor); ok {
			return circleWaiting(id, f.Project, circle)
		}
	}
	state, class := f.sentence()
	return Waiting{Kind: WaitPredecessor, Class: class, Root: id, RootProject: f.Project, Short: afterShort(id, f.Project),
		Text: fmt.Sprintf("waits for %s in %s: %s", id, f.Project, state)}
}

// sentence is the state of f in the words of a wait on it, and the class of that wait.
func (f ForeignTask) sentence() (string, WaitClass) {
	switch {
	case f.Backlog:
		return "it is in the backlog", WaitStuck
	case f.State == TaskCanceled:
		return "it was cancelled", WaitStuck
	case f.State == TaskFailed:
		return "it failed", WaitStuck
	case f.State == TaskPaused:
		return "it is paused", WaitStuck
	case f.State == TaskDone && f.Hook == HookFailed:
		return "merged, but its check after the merge failed", WaitStuck
	case f.State == TaskDone:
		return "merged, its check after the merge has not passed", WaitPlanned
	case f.Asks || f.State == TaskNeedsOwner:
		return "it waits for your answer", WaitStuck
	case f.State == TaskRunning:
		return "a worker is on it", WaitPlanned
	case f.State == TaskPostMerge:
		return "it is merging", WaitPlanned
	case f.State == TaskGating && f.MergesStopped:
		return fmt.Sprintf("in checks; merges of %s are stopped", f.Project), WaitStuck
	case f.State == TaskGating:
		return "in checks", WaitPlanned
	}
	return f.queuedSentence()
}

// queuedSentence is sentence for a queued task: its own wait goes before the pause of its project, as in WaitingOf.
func (f ForeignTask) queuedSentence() (string, WaitClass) {
	switch {
	case f.WaitsFor != "" && f.WaitsForProject != "" && f.WaitsForProject != f.Project:
		return fmt.Sprintf("it waits for %s in %s", f.WaitsFor, f.WaitsForProject), WaitPlanned
	case f.WaitsFor != "":
		return fmt.Sprintf("it waits for %s", f.WaitsFor), WaitPlanned
	case f.ProjectPaused && f.PausedUntil.IsZero():
		return f.Project + " is paused", WaitStuck
	case f.ProjectPaused:
		return f.Project + " is paused", WaitPlanned
	}
	return "in the queue", WaitPlanned
}

// circleTo returns the circle that next closes with the walked path; false when next is new.
func circleTo(path []TaskID, next TaskID) ([]TaskID, bool) {
	i := slices.Index(path, next)
	if i < 0 {
		return nil, false
	}
	return append(slices.Clone(path[i:]), next), true
}

// circleWaiting is the wait of a task whose waits lead into circle; root, of project unless empty, closes it.
func circleWaiting(root TaskID, project string, circle []TaskID) Waiting {
	ids := make([]string, len(circle))
	for i, id := range circle {
		ids[i] = string(id)
	}
	return Waiting{Kind: WaitPredecessor, Class: WaitStuck, Root: root, RootProject: project,
		Short: afterShort(root, project),
		Text:  fmt.Sprintf("waits in a circle: %s; remove one of these waits", strings.Join(ids, " -> "))}
}

// afterShort is the row form of a wait on task id; project is empty inside one project.
func afterShort(id TaskID, project string) string {
	if project == "" {
		return "after " + string(id)
	}
	return fmt.Sprintf("after %s (%s)", id, project)
}
