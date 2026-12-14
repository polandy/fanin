package scope

import (
	"path"
	"slices"
	"strings"
)

// CIGuardPaths are the CI paths compaction never globs over, besides the workflow directories and the project's
// quality.guard_paths.
var CIGuardPaths = []string{"scripts/check-*"}

// Merge returns allowed plus the entries of paths it does not hold yet, in input order. A list over MaxPaths is
// compacted by Compact first; one still over the cap is an ErrInvalid error (SCENARIOS SC-10).
func Merge(allowed, paths, guard []string) ([]string, error) {
	merged := slices.Clone(allowed)
	for _, p := range paths {
		if !slices.Contains(merged, p) {
			merged = append(merged, p)
		}
	}
	if len(merged) > MaxPaths {
		merged = Compact(merged, guard)
	}
	return merged, Validate(merged)
}

// Compact shrinks the exact files of paths deterministically: files of one directory sharing a basename prefix
// (up to the first "_" or ".") and extension become "dir/prefix*.ext", and when that is not enough the files of
// one directory sharing an extension become "dir/*.ext". A glob replaces its files where the first of them stood.
// Last, while still over the cap, the entries under the deepest directory holding two or more become "dir/**"
// (never a brace glob). It never covers a path of guard, WorkflowDirs or CIGuardPaths; globs
// and directories already in paths stay as they are (SCENARIOS SC-10).
func Compact(paths, guard []string) []string {
	guards := slices.Concat(guard, WorkflowDirs, CIGuardPaths)
	out := slices.Clone(paths)
	for _, key := range []func(dir, base string) string{prefixKey, extKey} {
		if len(out) <= MaxPaths {
			break
		}
		out = group(out, guards, key)
	}
	for len(out) > MaxPaths {
		next, ok := collapseDir(out, guards)
		if !ok {
			break
		}
		out = next
	}
	return out
}

// collapseDir replaces the entries under the deepest directory that holds two or more of them (ties: most entries,
// then name) by "dir/**", at the place of the first. It reports false when no such directory is safe to glob.
func collapseDir(paths, guards []string) ([]string, bool) {
	count := map[string]int{}
	for _, p := range paths {
		for _, d := range dirsOf(p) {
			count[d]++
		}
	}
	best := ""
	for d, n := range count {
		if n < 2 || touchesGuard(d+"/**", guards) {
			continue
		}
		depth, bestDepth := strings.Count(d, "/"), strings.Count(best, "/")
		if best == "" || depth > bestDepth || depth == bestDepth && (n > count[best] || n == count[best] && d < best) {
			best = d
		}
	}
	if best == "" {
		return paths, false
	}
	glob := best + "/**"
	var out []string
	placed := false
	for _, p := range paths {
		if !slices.Contains(dirsOf(p), best) {
			out = append(out, p)
			continue
		}
		if !placed {
			placed = true
			out = append(out, glob)
		}
	}
	return out, true
}

// dirsOf lists the glob-free directories above p, from its own directory up to the top directory.
func dirsOf(p string) []string {
	var dirs []string
	for d := path.Dir(p); d != "." && d != "/" && !strings.ContainsAny(d, globChars); d = path.Dir(d) {
		dirs = append(dirs, d)
	}
	return dirs
}

// prefixKey is the glob of base's prefix group: "x*.go" for x.go and x_test.go; empty when base has none.
func prefixKey(_, base string) string {
	ext := path.Ext(base)
	stem, _, _ := strings.Cut(strings.TrimSuffix(base, ext), "_")
	if ext == "" || stem == "" {
		return ""
	}
	return stem + "*" + ext
}

// extKey is the glob of base's extension group: "*.go"; empty when base has no extension.
func extKey(_, base string) string {
	if ext := path.Ext(base); ext != "" && ext != base {
		return "*" + ext
	}
	return ""
}

// group replaces each set of two or more exact files with the same dir and key by one glob, unless the glob
// could cover a guard path.
func group(paths, guards []string, key func(dir, base string) string) []string {
	globOf := func(p string) string {
		if !exactFile(p) {
			return ""
		}
		dir, base := path.Split(p)
		k := key(dir, base)
		if k == "" || strings.ContainsAny(dir, globChars) {
			return ""
		}
		return dir + k
	}
	count := map[string]int{}
	for _, p := range paths {
		if g := globOf(p); g != "" {
			count[g]++
		}
	}
	var out []string
	done := map[string]bool{}
	for _, p := range paths {
		g := globOf(p)
		if g == "" || count[g] < 2 || touchesGuard(g, guards) {
			out = append(out, p)
			continue
		}
		if !done[g] {
			done[g] = true
			out = append(out, g)
		}
	}
	return out
}

// touchesGuard reports whether glob could match a file some guard names: it matches a guard that is an exact
// path, and for any other guard it sits in a directory the guard can reach.
func touchesGuard(glob string, guards []string) bool {
	dir := path.Dir(glob)
	for _, g := range guards {
		if Match(glob, g) {
			return true
		}
		if exactFile(g) {
			continue
		}
		if Match(g, dir+"/x") || matchSegs(strings.Split(path.Dir(g), "/"), strings.Split(dir, "/")) {
			return true
		}
	}
	return false
}
