package scope

import (
	"path"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/pathglob"
)

// CompanionRule is one scope_companions rule: a task that owns a file matching When may take a file matching Allow
// that another started task holds (SCENARIOS SC-37).
type CompanionRule struct {
	When, Allow string
}

// The companions that follow from the task itself and need no scope_companions rule (SCENARIOS SC-38).
const (
	// CompanionReviewBlocker is a file an open blocker of the newest review of the task's own PR names.
	CompanionReviewBlocker = "review_blocker"
	// CompanionNewFile is a file the base branch lacks, in a directory where the task owns an existing file.
	CompanionNewFile = "new_file"
	// CompanionOwnDocs is a user doc, spec or scenario file of a task that owns a code file.
	CompanionOwnDocs = "own_docs"
	// CompanionTestSibling is the test file of a file the task owns.
	CompanionTestSibling = "test_sibling"
)

// ownDocDirs hold the docs CompanionOwnDocs covers.
var ownDocDirs = []string{"docs/user/", specDir, scenarioDir}

// docsDir holds no code file, whatever the extension.
const docsDir = "docs/"

// codeExts are the extensions of a code file.
var codeExts = []string{goExt, jsExt, ".mjs", ".cjs", ".jsx", ".ts", ".tsx", ".vue", ".svelte", ".css", ".html", ".py",
	".rb", ".rs", ".java", ".kt", ".swift", ".c", ".h", ".cc", ".cpp", ".cs", ".php", ".sh", ".sql", ".nix"}

// CompanionFacts is what the companion pass decides on.
type CompanionFacts struct {
	// Rules are the project's scope_companions.
	Rules []CompanionRule
	// BaseFiles are the files of the base branch.
	BaseFiles []string
	// Blockers are the texts of the open blockers of the newest review of the task's own PR.
	Blockers []string
	// OwnerPaths are the globs of the project's owner-path list and the list itself; no companion takes one.
	OwnerPaths []string
}

// Companion is a file another started task holds and the rule that lets the task take it.
type Companion struct {
	Path, Rule string
}

// TakenCompanions lists the files of f.Paths another open task holds that a rule lets the task take, each once.
func (f WidenFacts) TakenCompanions() []Companion {
	if f.Companions == nil {
		return nil
	}
	own := ownership{allowed: f.Allowed, files: Inside(f.Allowed, f.Companions.BaseFiles)}
	var out []Companion
	for _, p := range f.held() {
		if rule := f.Companions.ruleFor(own, p); rule != "" {
			out = append(out, Companion{Path: p, Rule: rule})
		}
	}
	return out
}

// StartedHolder is a started task whose allowed_paths cover a requested file (SCENARIOS SC-41 to SC-44).
type StartedHolder struct {
	// Allowed are its allowed_paths.
	Allowed []string
	// Changed are the files its branch changed against the base.
	Changed []string
	// Unread is true when Changed could not be read.
	Unread bool
}

// holding is how strongly a started task holds a file its allowed_paths cover.
type holding int

const (
	// holdsNothing is a file only a glob or directory covers.
	holdsNothing holding = iota
	// holdsFile is a file an entry names or the branch changed.
	holdsFile
	// holdsUnread is a file only a glob covers while the branch diff is unreadable.
	holdsUnread
)

// holding weighs h against the exact file p.
func (h StartedHolder) holding(p string) holding {
	switch {
	case !h.covers(p):
		return holdsNothing
	case NamedBy(h.Allowed, p), slices.Contains(h.Changed, p):
		return holdsFile
	case h.Unread:
		return holdsUnread
	}
	return holdsNothing
}

func (h StartedHolder) covers(p string) bool { return len(Inside(h.Allowed, []string{p})) > 0 }

// NamedBy reports whether an entry of allowed names the exact file p, not through a glob or directory.
func NamedBy(allowed []string, p string) bool {
	return slices.ContainsFunc(allowed, func(a string) bool { return a == p || !isPattern(a) && Match(a, p) })
}

// held lists the paths the allowed_paths of another open task cover, each once: on a question also a path its scope
// overlaps.
func (f WidenFacts) held() []string {
	var out []string
	for _, p := range f.Paths {
		if !slices.Contains(out, p) && (f.heldByScope(p) ||
			slices.ContainsFunc(f.Started, func(h StartedHolder) bool { return h.covers(p) })) {
			out = append(out, p)
		}
	}
	return out
}

// heldByScope reports whether a task of f.Others, which holds all its allowed_paths cover, holds p.
func (f WidenFacts) heldByScope(p string) bool {
	return slices.ContainsFunc(f.Others, func(o []string) bool {
		if f.Question {
			return slices.ContainsFunc(o, func(g string) bool { return Overlaps(g, p) })
		}
		return len(Inside(o, []string{p})) > 0
	})
}

// holding is the strongest holding of p by another open task; an unreadable diff wins, so no replacement is tried.
func (f WidenFacts) holding(p string) holding {
	out := holdsNothing
	if f.heldByScope(p) {
		out = holdsFile
	}
	for _, h := range f.Started {
		out = max(out, h.holding(p))
	}
	return out
}

// GlobOnly lists the covered files of f.Paths no other task names or changed and no companion rule covers.
func (f WidenFacts) GlobOnly() []string {
	taken := f.TakenCompanions()
	return slices.DeleteFunc(f.held(), func(p string) bool {
		return f.holding(p) != holdsNothing ||
			slices.ContainsFunc(taken, func(c Companion) bool { return c.Path == p })
	})
}

// checkHolders refuses a path another open task holds, unless every such path is a companion of the task's own
// change, and a covered path on the owner-path list; without the companion facts every covered path is refused
// (SCENARIOS SC-37, SC-38, SC-41 to SC-45).
func (f WidenFacts) checkHolders() Refusal {
	held := f.held()
	if len(held) == 0 {
		return ""
	}
	if f.Companions == nil {
		return RefusedOtherTask
	}
	taken := f.TakenCompanions()
	worst := holdsNothing
	for _, p := range held {
		if !slices.ContainsFunc(taken, func(c Companion) bool { return c.Path == p }) {
			worst = max(worst, f.holding(p))
		}
	}
	switch {
	case worst == holdsUnread:
		return RefusedUnreadable
	case worst == holdsFile:
		return RefusedOtherTask
	case len(Inside(f.Companions.OwnerPaths, held)) > 0:
		return RefusedOwnerPath
	}
	return ""
}

// ownership is what the task's allowed_paths cover: its entries and the files of the base branch inside them.
type ownership struct {
	allowed, files []string
}

// matches reports whether the task owns a file matching glob: one of the base, or an entry that names only such files.
func (o ownership) matches(glob string) bool {
	return len(Inside([]string{glob}, o.files)) > 0 ||
		slices.ContainsFunc(o.allowed, func(a string) bool { return pathglob.Covers(glob, a) })
}

// code reports whether the task owns a code file, on the base or named exactly.
func (o ownership) code() bool {
	return slices.ContainsFunc(o.files, isCode) ||
		slices.ContainsFunc(o.allowed, func(a string) bool { return exactFile(a) && isCode(a) })
}

// ruleFor names the rule that makes the exact file p a companion of what the task owns; empty is none.
func (c CompanionFacts) ruleFor(own ownership, p string) string {
	if !exactFile(p) {
		return ""
	}
	for _, r := range c.Rules {
		if Match(r.Allow, p) && own.matches(r.When) {
			return "scope_companions " + r.When + " -> " + r.Allow
		}
	}
	switch {
	case slices.ContainsFunc(c.Blockers, func(text string) bool { return namesFile(text, p) }):
		return CompanionReviewBlocker
	case testedFile(p) != "" && len(Inside(own.allowed, []string{testedFile(p)})) > 0:
		return CompanionTestSibling
	case !slices.Contains(c.BaseFiles, p) && slices.ContainsFunc(own.files, func(f string) bool { return path.Dir(f) == path.Dir(p) }):
		return CompanionNewFile
	case slices.ContainsFunc(ownDocDirs, func(d string) bool { return strings.HasPrefix(p, d) }) && own.code():
		return CompanionOwnDocs
	}
	return ""
}

func isCode(p string) bool {
	return !strings.HasPrefix(p, docsDir) && slices.Contains(codeExts, path.Ext(p))
}

// namesFile reports whether text names the whole path p, not a longer path that holds it.
func namesFile(text, p string) bool {
	for at := 0; ; {
		i := strings.Index(text[at:], p)
		if i < 0 {
			return false
		}
		start, end := at+i, at+i+len(p)
		if (start == 0 || !pathByte(text[start-1])) && endsPath(text[end:]) {
			return true
		}
		at = start + 1
	}
}

// endsPath reports whether a path ends before rest; a full stop that ends a sentence is no part of it.
func endsPath(rest string) bool {
	rest = strings.TrimPrefix(rest, ".")
	return rest == "" || !pathByte(rest[0])
}

// pathByte reports whether c may be part of a path; any byte outside ASCII may.
func pathByte(c byte) bool {
	return c >= 0x80 || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		strings.IndexByte("._-/@+", c) >= 0
}
