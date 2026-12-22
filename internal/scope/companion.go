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

// held lists the paths another open task holds, each once: on a question also a path its scope overlaps.
func (f WidenFacts) held() []string {
	var out []string
	for _, p := range f.Paths {
		if !slices.Contains(out, p) && slices.ContainsFunc(f.Others, func(o []string) bool {
			if f.Question {
				return slices.ContainsFunc(o, func(g string) bool { return Overlaps(g, p) })
			}
			return len(Inside(o, []string{p})) > 0
		}) {
			out = append(out, p)
		}
	}
	return out
}

// checkHolders refuses a path another open task holds, unless every such path is a companion of the task's own
// change and none is on the owner-path list (SCENARIOS SC-37, SC-38).
func (f WidenFacts) checkHolders() Refusal {
	held := f.held()
	if len(held) == 0 {
		return ""
	}
	if len(f.TakenCompanions()) < len(held) {
		return RefusedOtherTask
	}
	if len(Inside(f.Companions.OwnerPaths, held)) > 0 {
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
