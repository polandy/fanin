package scope

import (
	"github.com/polandy/fanin/internal/pathglob"
	"slices"
	"strings"
)

// MaxSelfWidened caps the files fanind adds to one task's allowed_paths on its own in one fix round
// (SCENARIOS SC-5, SC-39).
const MaxSelfWidened = 10

// WorkflowDirs are the forge workflow directories fanind never widens a scope into on its own.
var WorkflowDirs = pathglob.WorkflowDirs

// DocDirs are the documentation directories whose exact files fanind widens into even where scope_auto_widen is off.
var DocDirs = []string{"docs/dev/", "docs/user/"}

// globChars mark a path as a glob, not an exact file.
const globChars = "*?["

// Refusal names the rule that kept fanind from widening a scope on its own; empty means it may (SCENARIOS SC-5).
type Refusal string

// The rules CheckWiden applies, in its order.
const (
	// RefusedFenced is a learn, webhook or verify-maintain task of a project that switched its fence off (SCENARIOS SC-61).
	RefusedFenced  Refusal = "the task is a learn, webhook or verify-maintain task, whose scope fanind never widens under scope_mode advise"
	RefusedOff     Refusal = "scope_auto_widen is off for the project"
	RefusedNotFile Refusal = "not every path is an exact file path"
	// RefusedShared is a shared path: a task changes it unowned only to tighten it, so a loosening is the owner's
	// (SCENARIOS SC-35).
	RefusedShared    Refusal = "a path is a shared path (scope_shared_paths) that the diff loosens"
	RefusedGuard     Refusal = "a path matches quality.guard_paths"
	RefusedWorkflow  Refusal = "a path is in a forge workflow directory"
	RefusedProtected Refusal = "a path is protected (CI, verify, guard, lint, scope or secret file)"
	RefusedOtherTask Refusal = "a path is in the allowed_paths of another open task"
	RefusedSelfCap   Refusal = "fanind would widen more than 10 files of this task on its own in this round"
	RefusedEntryCap  Refusal = "allowed_paths would hold more than 20 entries"
	// RefusedOwnerPath is a companion another task holds that the project's owner-path list names (SCENARIOS SC-38).
	RefusedOwnerPath Refusal = "a path another open task holds is on the owner-path list (gate.owner_paths_file)"
	// RefusedUnreadable is a held path whose review result, base tree, owner-path list or holder's branch diff fanind
	// cannot read (SCENARIOS SC-38, SC-44).
	RefusedUnreadable Refusal = "another open task holds a path, and the review result, base tree, owner-path " +
		"list or branch diff that could allow it is unreadable"
	// RefusedSerialHolder replaces RefusedOtherTask in a serial_parallel disjoint or optimistic project: the owner
	// decides, and no task is replaced (SCENARIOS CH-62, CH-93).
	RefusedSerialHolder Refusal = "a path is in the allowed_paths of another open task of this serial project " +
		"(serial_parallel: disjoint or optimistic)"
)

// WidenFacts is what CheckWiden decides on.
type WidenFacts struct {
	// Paths are the files to add.
	Paths []string
	// Allowed is the task's allowed_paths now.
	Allowed []string
	// SelfWidened counts the files fanind added to the task on its own in this fix round.
	SelfWidened int
	// GuardPaths are the project's quality.guard_paths.
	GuardPaths []string
	// Others are the allowed_paths of the project's other open tasks.
	Others [][]string
	// Started are the other open tasks weighed by their branch diff instead of their globs (SCENARIOS SC-41).
	Started []StartedHolder
	// Shared are the project's scope_shared_paths.
	Shared []string
	// Enabled is the project's scope_auto_widen.
	Enabled bool
	// Fenced refuses every path, docs and companions included (SCENARIOS SC-61).
	Fenced bool
	// Question marks the paths of a worker's scope question that recommends widening: globs and directories are
	// allowed, every protected path is refused (SCENARIOS SC-30).
	Question bool
	// Companions, when set, lets a file another started task holds pass as a companion (SCENARIOS SC-37, SC-38).
	Companions *CompanionFacts
}

// SecretLike are the secret-like paths no automatic widening takes.
var SecretLike = []string{"secrets/", "**/*.pem", "**/*.key", "**/.env*", "**/*secret*", "**/id_rsa*"}

// VerifyScripts are the verify and CI mirror scripts no automatic widening takes.
var VerifyScripts = pathglob.VerifyScripts

// Protected lists the paths that touch a protected file: the project's guard paths, forge workflow directories and
// other CI directories, verify scripts, lint and scope config, and secret-like files (SCENARIOS SC-30). A glob or
// directory counts when it may cover one.
func Protected(guard, paths []string) []string {
	prot := slices.Concat(guard, pathglob.OwnerGoPaths, pathglob.LoosenCheckPaths, CIGuardPaths,
		ProtectedPaths, SecretLike)
	return slices.DeleteFunc(slices.Clone(paths), func(p string) bool {
		if IsFeatureMap(p) && !slices.ContainsFunc(slices.Concat(guard, WorkflowDirs, CIGuardPaths, VerifyScripts,
			SecretLike), func(g string) bool { return Overlaps(g, p) }) {
			return true
		}
		return !slices.ContainsFunc(prot, func(g string) bool { return Overlaps(g, p) })
	})
}

// FeatureMapGlob matches a project's feature maps, which its review rules require to be kept up to date.
const FeatureMapGlob = ".claude/skills/verify-*/features/*.md"

// IsFeatureMap reports whether p is one exact feature map file; those count as docs, not as Claude config.
func IsFeatureMap(p string) bool {
	return exactFile(p) && Match(FeatureMapGlob, p)
}

// Overlaps reports whether patterns a and b may name a common file: an exact file only when the other matches it,
// two globs or directories by their literal prefix, so it errs on the side of overlapping (SCENARIOS SC-31).
func Overlaps(a, b string) bool {
	if Match(a, b) || Match(b, a) {
		return true
	}
	la, lb := literal(a), literal(b)
	if la == "" || lb == "" || !isPattern(a) || !isPattern(b) {
		return false
	}
	return strings.HasPrefix(la, lb) || strings.HasPrefix(lb, la)
}

// PathsOverlap reports whether some file could match an entry of a and one of b (Overlaps); an empty list is no
// scope and overlaps every list (SCENARIOS CH-61).
func PathsOverlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	return slices.ContainsFunc(a, func(x string) bool {
		return slices.ContainsFunc(b, func(y string) bool { return Overlaps(x, y) })
	})
}

// PathsOverlapExcept is PathsOverlap with the shared paths left out of both lists: two tasks that share only them
// do not overlap, a list of shared paths only overlaps no scoped list, an empty list still every list (SC-34).
func PathsOverlapExcept(shared []string) func(a, b []string) bool {
	return func(a, b []string) bool {
		if len(a) == 0 || len(b) == 0 {
			return true
		}
		fa, fb := withoutShared(a, shared), withoutShared(b, shared)
		if len(fa) == 0 || len(fb) == 0 {
			return false
		}
		return PathsOverlap(fa, fb)
	}
}

// withoutShared is paths without the entries that name a shared path.
func withoutShared(paths, shared []string) []string {
	return slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return slices.Contains(shared, p) })
}

// literal is p up to its first glob character.
func literal(p string) string {
	if i := strings.IndexAny(p, globChars); i >= 0 {
		return p[:i]
	}
	return p
}

func isPattern(p string) bool { return strings.ContainsAny(p, globChars) || strings.HasSuffix(p, "/") }

// CheckWiden returns the first rule that keeps fanind from adding f.Paths to the scope on its own, or "" when it
// may: switched on, exact files only, no guard path, no workflow file, none another open task holds unless it is a
// companion of the task's own change, and both caps kept (SCENARIOS SC-4, SC-5, SC-37, SC-41).
func CheckWiden(f WidenFacts) Refusal {
	if f.Fenced {
		return RefusedFenced
	}
	if slices.ContainsFunc(f.Paths, func(p string) bool { return slices.Contains(f.Shared, p) }) {
		return RefusedShared
	}
	if !f.Enabled && !f.docsOnly() {
		return RefusedOff
	}
	if len(f.Paths) == 0 || Validate(f.Paths) != nil ||
		!f.Question && slices.ContainsFunc(f.Paths, func(p string) bool { return !exactFile(p) }) {
		return RefusedNotFile
	}
	if f.Question {
		return f.checkQuestion()
	}
	if len(Inside(f.GuardPaths, f.Paths)) > 0 {
		return RefusedGuard
	}
	if len(Inside(WorkflowDirs, f.Paths)) > 0 {
		return RefusedWorkflow
	}
	if len(Protected(f.GuardPaths, f.Paths)) > 0 {
		return RefusedProtected
	}
	if r := f.checkHolders(); r != "" {
		return r
	}
	return f.checkCaps()
}

// docsOnly reports whether every path is an exact file under DocDirs and none is protected or a guard path.
func (f WidenFacts) docsOnly() bool {
	return len(f.Paths) > 0 && !slices.ContainsFunc(f.Paths, func(p string) bool {
		return !exactFile(p) || !IsFeatureMap(p) &&
			!slices.ContainsFunc(DocDirs, func(d string) bool { return strings.HasPrefix(p, d) })
	}) && len(Protected(f.GuardPaths, f.Paths)) == 0
}

// checkQuestion is the protected and other-task rule for the paths of a worker's scope question.
func (f WidenFacts) checkQuestion() Refusal {
	if len(Protected(f.GuardPaths, f.Paths)) > 0 {
		return RefusedProtected
	}
	if r := f.checkHolders(); r != "" {
		return r
	}
	return f.checkCaps()
}

// checkCaps is the self-widened and entry cap.
func (f WidenFacts) checkCaps() Refusal {
	added := Added(f.Allowed, f.Paths)
	if f.SelfWidened+len(added) > MaxSelfWidened {
		return RefusedSelfCap
	}
	if _, err := Merge(f.Allowed, added, f.GuardPaths); err != nil {
		return RefusedEntryCap
	}
	return ""
}

// ExactFile reports whether p names one file: no glob and no directory.
func ExactFile(p string) bool { return exactFile(p) }

// Added lists the entries of paths no entry of allowed holds yet, each once, in input order. A glob or directory
// is held only by an entry that covers every file it may name.
func Added(allowed, paths []string) []string {
	var out []string
	for _, p := range paths {
		if !slices.Contains(out, p) && !owned(allowed, p) {
			out = append(out, p)
		}
	}
	return out
}

// owned reports whether an entry of allowed holds the file p, or all that the pattern p may name.
func owned(allowed []string, p string) bool {
	return slices.ContainsFunc(allowed, func(a string) bool {
		return a == p || pathglob.Covers(a, p) || !isPattern(p) && Match(a, p)
	})
}

// exactFile reports whether p names one file as git does: valid, no glob character, no escape (SCENARIOS SC-52) and no
// trailing "/".
func exactFile(p string) bool {
	return pathglob.Validate([]string{p}) == nil && !strings.ContainsAny(p, globChars+`\`) && !strings.HasSuffix(p, "/")
}

// ExpandBraces expands each {a,b} group in paths and drops a path whose braces cannot be expanded, each result
// once, in input order, so no brace pattern is stored as a literal path (SCENARIOS SC-31).
func ExpandBraces(paths []string) []string {
	var out []string
	for _, p := range paths {
		exp, ok := pathglob.ExpandBraces(p)
		if !ok {
			continue
		}
		for _, e := range exp {
			if !slices.Contains(out, e) {
				out = append(out, e)
			}
		}
	}
	return out
}
