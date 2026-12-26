// Package pathglob validates and matches the repo-relative path globs of allowed_paths and guard paths. It is a
// leaf: config and scope both use it, so configuration does not depend on the forge layer (SCENARIOS QL-36).
package pathglob

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
)

const (
	// MaxPaths caps the allowed_paths of one task.
	MaxPaths = 20
	// anyDirs is the glob segment that matches zero or more directories.
	anyDirs = "**"
)

// WorkflowDirs are the forge workflow directories fanind never widens a scope into on its own.
var WorkflowDirs = []string{".github/workflows/", ".gitea/workflows/", ".forgejo/workflows/"}

// CIGuardPaths are the CI paths compaction never globs over, besides the workflow directories and the project's
// quality.guard_paths.
var CIGuardPaths = []string{"scripts/check-*"}

// VerifyScripts are the verify and CI mirror scripts no automatic widening takes.
var VerifyScripts = []string{"scripts/verify*", "scripts/ci*", "scripts/check-*"}

var (
	secretDirs = []string{"secrets/"}
	// toolConfig is the agent, build and lint config.
	toolConfig = []string{".claude/", "Makefile", ".golangci*"}
)

// The fixed protected paths of every project, which no config removes: the gate holds a PR on them and no automatic
// widening takes them (SCENARIOS QL-57, QL-58, SC-66).
var (
	// OwnerGoPaths are the files whose every change needs the owner's go.
	OwnerGoPaths = slices.Concat(WorkflowDirs, secretDirs)
	// LoosenCheckPaths are the files whose loosening needs it.
	LoosenCheckPaths = slices.Concat(toolConfig, VerifyScripts)
)

// ProtectedPaths are the forge, agent, build, secret and lint config paths fanind never adds to a scope on its own.
var ProtectedPaths = slices.Concat([]string{".github/", ".gitea/", ".forgejo/"}, toolConfig, secretDirs)

// ErrInvalid is an allowed_paths entry that breaks a rule of Validate.
var ErrInvalid = errors.New("scope: invalid allowed_paths")

// Validate checks paths: at most MaxPaths repo-relative paths or globs, none empty, absolute, with a drive
// prefix, a backslash (so no UNC path), a ".." segment, a control character or a malformed glob.
func Validate(paths []string) error {
	if len(paths) > MaxPaths {
		return fmt.Errorf("%w: %d entries; give at most %d paths or globs", ErrInvalid, len(paths), MaxPaths)
	}
	for _, p := range paths {
		if err := validOne(p); err != nil {
			return fmt.Errorf("%w: entry %q %s", ErrInvalid, p, err.Error())
		}
	}
	return nil
}

func validOne(p string) error {
	switch {
	case strings.TrimSpace(p) == "":
		return errors.New("is empty; give a repo-relative path such as internal/gate/")
	case strings.IndexFunc(p, unicode.IsControl) >= 0:
		return errors.New("holds a control character; remove it")
	case strings.HasPrefix(p, "/"):
		return errors.New("is absolute; give it relative to the repo root")
	case strings.Contains(Unescape(p), `\`):
		return errors.New(`holds a backslash that escapes nothing (a UNC or Windows path); use / between directories, ` +
			`and \[ \] \* \? for a literal bracket, star or question mark`)
	case len(p) >= 2 && p[1] == ':':
		return errors.New("has a drive prefix; give it relative to the repo root")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return errors.New("has a .. segment; name a path inside the repo")
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Errorf("is no valid glob (%w); fix the pattern", err)
		}
	}
	return nil
}

// Unescape drops the backslash of each escaped glob metacharacter (\[ \] \* \?).
func Unescape(p string) string {
	return escapes.Replace(p)
}

var escapes = strings.NewReplacer(`\[`, "[", `\]`, "]", `\*`, "*", `\?`, "?")

// Match reports whether file is inside pattern: a path ending in "/" holds everything below it, "*" stays in one
// directory and a "**" segment spans any number of directories.
func Match(pattern, file string) bool {
	return matchSegs(strings.Split(dirGlob(pattern), "/"), strings.Split(file, "/"))
}

func matchSegs(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == anyDirs {
		for i := 0; i <= len(segs); i++ {
			if matchSegs(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	ok, err := path.Match(pat[0], segs[0])
	return err == nil && ok && matchSegs(pat[1:], segs[1:])
}

// Covers reports whether every file glob may name also matches pattern, judged conservatively: a "*" or "**" of glob
// is covered only by a pattern segment that matches it as text, and a "**" of glob only by a "**" of pattern.
func Covers(pattern, glob string) bool {
	return coverSegs(strings.Split(dirGlob(pattern), "/"), strings.Split(dirGlob(glob), "/"))
}

// dirGlob turns a path ending in "/" into the glob of everything below it.
func dirGlob(p string) string {
	if dir, ok := strings.CutSuffix(p, "/"); ok {
		return dir + "/" + anyDirs
	}
	return p
}

func coverSegs(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == anyDirs {
		for i := 0; i <= len(segs); i++ {
			if coverSegs(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 || segs[0] == anyDirs {
		return false
	}
	ok, err := path.Match(pat[0], segs[0])
	return err == nil && ok && coverSegs(pat[1:], segs[1:])
}

// ExpandBraces expands each {a,b} group of p, as a shell does, into at most MaxPaths paths; ok is false for an
// unbalanced or nested brace or more expansions, so the caller drops p. A path without a brace is itself.
func ExpandBraces(p string) (paths []string, ok bool) {
	open := strings.IndexByte(p, '{')
	if open < 0 {
		if strings.Contains(p, "}") {
			return nil, false
		}
		return []string{p}, true
	}
	n := strings.IndexByte(p[open:], '}')
	if n < 0 || strings.Contains(p[:open], "}") {
		return nil, false
	}
	body := p[open+1 : open+n]
	if strings.Contains(body, "{") {
		return nil, false
	}
	rest, ok := ExpandBraces(p[open+n+1:])
	if !ok {
		return nil, false
	}
	for _, alt := range strings.Split(body, ",") {
		for _, r := range rest {
			if len(paths) == MaxPaths {
				return nil, false
			}
			paths = append(paths, p[:open]+alt+r)
		}
	}
	return paths, true
}
