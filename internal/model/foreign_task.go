package model

import (
	"fmt"
	"time"
)

// ForeignSource is what NewForeignTask reads about a task of another project; the scheduler and the API each fill it.
type ForeignSource struct {
	// Asked holds the tasks with an open owner question.
	Asked map[TaskID]bool
	// Pause is when the pause of a project ends, zero for never; ok is false for a project that is not paused.
	Pause func(project string) (until time.Time, ok bool)
	// MergesStopped reports whether a hold stops the merge of a gating task.
	MergesStopped func(Task) (bool, error)
	// End is the task at the end of the superseded_by chain from an after ID; Hook is a done task's hook outcome.
	End  func(TaskID) (Task, error)
	Hook func(TaskID) (HookOutcome, error)
}

// NewForeignTask is what a wait on task t of another project says about it, without its hook outcome, which depends on
// the level of the wait (SCENARIOS XP-10, XP-19). On an error it returns what it has read so far.
func NewForeignTask(t Task, src ForeignSource) (ForeignTask, error) {
	f := ForeignTask{Project: t.Project, State: t.State, Backlog: t.State == TaskBacklog, Asks: src.Asked[t.ID]}
	f.PausedUntil, f.ProjectPaused = src.Pause(t.Project)
	var err error
	switch t.State {
	case TaskGating:
		if f.MergesStopped, err = src.MergesStopped(t); err != nil {
			return f, err
		}
	case TaskQueued:
		on, open, err := firstOpenAfter(t, src)
		if err != nil {
			return f, fmt.Errorf("read the waits of task %s: %w", t.ID, err)
		}
		if open {
			f.WaitsFor = on.ID
		}
		if open && on.Project != t.Project {
			f.WaitsForProject = on.Project
		}
	}
	return f, nil
}

// firstOpenAfter is the task the first unmet wait of t resolves to; false when every wait is met.
func firstOpenAfter(t Task, src ForeignSource) (Task, bool, error) {
	for _, dep := range t.After {
		end, err := src.End(dep)
		if err != nil {
			return Task{}, false, fmt.Errorf("resolve wait %s: %w", dep, err)
		}
		if end.State != TaskDone {
			return end, true, nil
		}
		if !t.NeedsVerified(dep) {
			continue
		}
		out, err := src.Hook(end.ID)
		if err != nil {
			return Task{}, false, err
		}
		if out != HookPassed {
			return end, true, nil
		}
	}
	return Task{}, false, nil
}
