// Package timingfix tells a diff that only loosens test timing from a root-cause fix (SCENARIOS QL-37, QL-38).
package timingfix

import (
	"regexp"
	"strings"
)

// Patch is the hunk text of one changed file.
type Patch struct {
	File  string
	Patch string
}

// Finding is one added timing line of a test file.
type Finding struct {
	File string
	Line string
}

const (
	hunkMark    = "@@"
	addedMark   = "+"
	removedMark = "-"
	docExt      = ".md"
)

var (
	testFileRe = regexp.MustCompile(`(_test\.go|\.(spec|test)\.[cm]?[jt]sx?|_test\.py)$|` +
		`(^|/)(tests?|e2e|__tests__|testdata)/|(^|/)(test_[^/]*\.py|conftest\.py|pytest\.ini)$|` +
		`(^|/)(playwright|vitest|jest|cypress|karma)\.config\.[cm]?[jt]s$`)
	timingRe = regexp.MustCompile(`(?i)timeout|deadline|\bsleep|\.slow\(|\bretr(y|ies)|\bskip(now|f|if)?\s*\(|` +
		`\.skip\b|mark\.skip|\bfixme\b|flaky|time\.(second|millisecond|minute)`)
	commentPrefixes = []string{"//", "#", "/*", "*", "<!--"}
)

// TestFile reports whether path is a test file or a test runner's config.
func TestFile(path string) bool { return testFileRe.MatchString(path) }

// Only returns the added timing lines of patches when the diff changes test timing and nothing else: every file is
// a test file or a Markdown doc, and every changed code line in the test files is a timing line or a removed line
// an added timing line only extends. Any other change counts as a seam and Only returns nil; so does a test file
// without hunks, which cannot be judged.
func Only(patches []Patch) []Finding {
	var found []Finding
	for _, p := range patches {
		if strings.HasSuffix(p.File, docExt) {
			continue
		}
		if !TestFile(p.File) || strings.TrimSpace(p.Patch) == "" {
			return nil
		}
		removed, added := changed(p.Patch)
		var timing []string
		for _, a := range added {
			if !timingRe.MatchString(a) {
				return nil
			}
			timing = append(timing, a)
			found = append(found, Finding{File: p.File, Line: a})
		}
		for _, r := range removed {
			if !timingRe.MatchString(r) && !extended(r, timing) {
				return nil
			}
		}
	}
	return found
}

// changed returns the removed and added code lines of patch, trimmed, without blank and comment lines.
func changed(patch string) (removed, added []string) {
	inHunk := false
	for l := range strings.Lines(patch) {
		l = strings.TrimRight(l, "\r\n")
		switch {
		case strings.HasPrefix(l, hunkMark):
			inHunk = true
		case !inHunk:
		case strings.HasPrefix(l, addedMark):
			if t, ok := code(l[1:]); ok {
				added = append(added, t)
			}
		case strings.HasPrefix(l, removedMark):
			if t, ok := code(l[1:]); ok {
				removed = append(removed, t)
			}
		}
	}
	return removed, added
}

func code(line string) (string, bool) {
	t := strings.TrimSpace(line)
	if t == "" {
		return "", false
	}
	for _, c := range commentPrefixes {
		if strings.HasPrefix(t, c) {
			return "", false
		}
	}
	return t, true
}

// extended reports whether one of the added lines is r with a single insertion, as `f()` becoming `f({ timeout: n })`.
func extended(r string, added []string) bool {
	rc := compact(r)
	for _, a := range added {
		ac := compact(a)
		if len(ac) <= len(rc) {
			continue
		}
		p := 0
		for p < len(rc) && rc[p] == ac[p] {
			p++
		}
		s := 0
		for s < len(rc)-p && rc[len(rc)-1-s] == ac[len(ac)-1-s] {
			s++
		}
		if p+s == len(rc) {
			return true
		}
	}
	return false
}

func compact(s string) string { return strings.Join(strings.Fields(s), "") }
