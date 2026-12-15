package scope

import (
	"github.com/polandy/fanin/internal/pathglob"
	"slices"
	"strings"
)

// MaxSelfWidened caps the files fanind adds to one task's allowed_paths on its own, summed over the task's life
// (SCENARIOS SC-5).
const MaxSelfWidened = 10

// WorkflowDirs are the forge workflow directories fanind never widens a scope into on its own.
var WorkflowDirs = pathglob.WorkflowDirs

// globChars mark a path as a glob, not an exact file.
const globChars = "*?["

// Refusal names the rule that kept fanind from widening a scope on its own; empty means it may (SCENARIOS SC-5).
type Refusal string

// The rules CheckWiden applies, in its order.
const (
	RefusedOff       Refusal = "scope_auto_widen is off for the project"
	RefusedNotFile   Refusal = "not every path is an exact file path"
	RefusedGuard     Refusal = "a path matches quality.guard_paths"
	RefusedWorkflow  Refusal = "a path is in a forge workflow directory"
	RefusedOtherTask Refusal = "a path is in the allowed_paths of another open task"
	RefusedSelfCap   Refusal = "fanind would widen more than 10 files of this task on its own"
	RefusedEntryCap  Refusal = "allowed_paths would hold more than 20 entries"
)

// WidenFacts is what CheckWiden decides on.
type WidenFacts struct {
	// Paths are the files to add.
	Paths []string
	// Allowed is the task's allowed_paths now.
	Allowed []string
	// SelfWidened counts the files fanind added to the task on its own before.
	SelfWidened int
	// GuardPaths are the project's quality.guard_paths.
	GuardPaths []string
	// Others are the allowed_paths of the project's other open tasks.
	Others [][]string
	// Enabled is the project's scope_auto_widen.
	Enabled bool
}

// CheckWiden returns the first rule that keeps fanind from adding f.Paths to the scope on its own, or "" when it
// may: switched on, exact files only, no guard path, no workflow file, none in another open task's scope, and both
// caps kept (SCENARIOS SC-4, SC-5).
func CheckWiden(f WidenFacts) Refusal {
	if !f.Enabled {
		return RefusedOff
	}
	if len(f.Paths) == 0 || slices.ContainsFunc(f.Paths, func(p string) bool { return !exactFile(p) }) {
		return RefusedNotFile
	}
	if len(Inside(f.GuardPaths, f.Paths)) > 0 {
		return RefusedGuard
	}
	if len(Inside(WorkflowDirs, f.Paths)) > 0 {
		return RefusedWorkflow
	}
	if slices.ContainsFunc(f.Others, func(o []string) bool { return len(Inside(o, f.Paths)) > 0 }) {
		return RefusedOtherTask
	}
	added := Added(f.Allowed, f.Paths)
	if f.SelfWidened+len(added) > MaxSelfWidened {
		return RefusedSelfCap
	}
	if _, err := Merge(f.Allowed, added, f.GuardPaths); err != nil {
		return RefusedEntryCap
	}
	return ""
}

// Added lists the files of paths no entry of allowed holds yet, each once, in input order.
func Added(allowed, paths []string) []string {
	var out []string
	for _, p := range paths {
		if !slices.Contains(out, p) && len(Inside(allowed, []string{p})) == 0 {
			out = append(out, p)
		}
	}
	return out
}

// exactFile reports whether p names one file: valid, no glob character and no trailing "/".
func exactFile(p string) bool {
	return pathglob.Validate([]string{p}) == nil && !strings.ContainsAny(p, globChars) && !strings.HasSuffix(p, "/")
}
