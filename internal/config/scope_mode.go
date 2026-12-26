package config

import "github.com/polandy/fanin/internal/model"

// ScopeMode says what a task's allowed_paths are in a project (ADR-0037).
type ScopeMode string

// The modes of scope_mode; an empty one is ScopeEnforce.
const (
	// ScopeEnforce makes allowed_paths a fence: a file outside is refused, widened or asked about.
	ScopeEnforce ScopeMode = "enforce"
	// ScopeAdvise makes allowed_paths a hint for lane, order and review; no file outside stops a worker.
	ScopeAdvise ScopeMode = "advise"
)

// ScopeAdvises reports whether the allowed_paths of t are only a hint in p; a fenced task keeps its fence
// (SCENARIOS SC-57, SC-61).
func (p Project) ScopeAdvises(t model.Task) bool { return p.ScopeMode == ScopeAdvise && !t.Fenced() }
