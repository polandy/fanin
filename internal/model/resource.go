package model

import "time"

// ResourceKind names a thing fanin creates outside the store and records in the resources table (SCENARIOS SW-6).
type ResourceKind string

// The resource kinds.
const (
	ResourceWorktree       ResourceKind = "worktree"
	ResourceReviewWorktree ResourceKind = "review_worktree"
	ResourcePane           ResourceKind = "pane"
	ResourceLocalBranch    ResourceKind = "local_branch"
	ResourceRunDir         ResourceKind = "run_dir"
)

// AllResourceKinds lists every ResourceKind in the order the reaper removes them: a worktree before its branch.
var AllResourceKinds = []ResourceKind{ResourcePane, ResourceReviewWorktree, ResourceWorktree, ResourceLocalBranch,
	ResourceRunDir}

// ParseResourceKind reads a stored resource kind; an unknown value is ErrUnknownValue.
func ParseResourceKind(s string) (ResourceKind, error) {
	return parse("resource kind", s, AllResourceKinds)
}

// ResourceDirty is the last error of a worktree the reaper keeps because it has uncommitted files (SCENARIOS SW-9).
const ResourceDirty = "dirty"

// ResourceUnreachable is the last error of a resource whose host is not up: nothing was tried or judged there
// (SCENARIOS RH-27).
const ResourceUnreachable = "unreachable"

// Resource is one registered resource. Locator finds it: a path, an agent name or <checkout>:<branch>.
type Resource struct {
	ID      int64
	Kind    ResourceKind
	Locator string
	Project string
	TaskID  TaskID
	RunID   RunID
	// CreatedAt is when it was registered, ReleasedAt when it was removed; zero while it is open.
	CreatedAt  time.Time
	ReleasedAt time.Time
	// LastError is the reaper's last failure on it, ResourceDirty for a kept dirty worktree,
	// ResourceUnreachable for one on a host that is not up; empty for none.
	LastError string
}
