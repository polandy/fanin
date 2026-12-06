package model

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// FixCause is the red cause a fix-lane task fixes: the digest cause key when fanind made the task, plus the test
// names and repository files the task concerns (SCENARIOS CH-39).
type FixCause struct {
	// Key is the digest cause key (check, kind, tests) or the suspect key; empty for an owner-written task.
	Key string
	// Tests are the sorted, distinct test names, without package and subtest.
	Tests []string
	// Files are the sorted, distinct repository file paths.
	Files []string
}

// FixMatch is the open lane task a new fix task duplicates and what they share.
type FixMatch struct {
	Task TaskID
	Why  string
}

// FixDuplicateDetail leads the fix_duplicate event detail and the waiting reason of a duplicate.
const FixDuplicateDetail = "duplicate of fix task "

var (
	testToken = regexp.MustCompile(`\bTest[A-Z0-9_][A-Za-z0-9_]*`)
	fileToken = regexp.MustCompile(`[A-Za-z0-9_.\-]+(?:/[A-Za-z0-9_.\-]+)*\.(?:go|yaml|yml|json|sql|md|js|ts|sh|nix|toml|mod)\b`)
)

// CauseOfText reads the exact test names and file paths text names; key is the digest cause key when there is one.
func CauseOfText(key, text string) FixCause {
	c := FixCause{Key: key}
	c.Tests = distinct(testToken.FindAllString(text, -1))
	for _, f := range fileToken.FindAllString(text, -1) {
		if strings.Contains(f, "/") || strings.HasSuffix(f, "_test.go") {
			c.Files = append(c.Files, f)
		}
	}
	c.Files = distinct(c.Files)
	return c
}

// TestName reduces a digest test identifier such as "pkg/path.TestX/sub" to its top-level test name "TestX".
func TestName(id string) string {
	if m := testToken.FindString(id); m != "" {
		return m
	}
	return id
}

// WithTests adds the top-level names of the digest test ids to c.
func (c FixCause) WithTests(ids ...string) FixCause {
	names := slices.Clone(c.Tests)
	for _, id := range ids {
		names = append(names, TestName(id))
	}
	c.Tests = distinct(names)
	return c
}

// Empty reports whether c names nothing a match could use.
func (c FixCause) Empty() bool { return c.Key == "" && len(c.Tests) == 0 && len(c.Files) == 0 }

// Overlap says what c and o share: the same cause key, a test name or a file. The check name alone is no match.
func (c FixCause) Overlap(o FixCause) (string, bool) {
	if c.Key != "" && c.Key == o.Key {
		return "the same cause " + strings.ReplaceAll(c.Key, "\n", " "), true
	}
	for _, t := range c.Tests {
		if slices.Contains(o.Tests, t) {
			return "the same test " + t, true
		}
	}
	for _, f := range c.Files {
		if slices.Contains(o.Files, f) {
			return "the same file " + f, true
		}
	}
	return "", false
}

// DuplicateWaiting is the reason a queued duplicate waits.
func (m FixMatch) DuplicateWaiting() string {
	why := m.Why
	if why == "" {
		why = "it fixes the same cause"
	}
	return fmt.Sprintf("%s%s: %s; it is cancelled when that task merges and starts when it fails or is cancelled",
		FixDuplicateDetail, m.Task, why)
}

func distinct(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}
