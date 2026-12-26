// Package featuremap reads a verify skill's feature map and maps a PR's changed files to the features to drive
// (docs/dev/spec/verify.md, SCENARIOS VF-15 to VF-17).
package featuremap

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/scope"
)

// Sentinels of Load, matched with errors.Is.
var (
	// ErrUnreadable is a feature directory or file that cannot be read.
	ErrUnreadable = errors.New("featuremap: unreadable")
	// ErrInvalid is a feature file with bad frontmatter: none, an unknown key, no name, or no valid paths.
	ErrInvalid = errors.New("featuremap: invalid feature file")
	// ErrDuplicate is a feature name that two files declare.
	ErrDuplicate = errors.New("featuremap: duplicate feature name")
)

const (
	fileExt     = ".md"
	fenceLine   = "---"
	exemptGlob  = ".claude/skills/verify-*/"
	frontmatter = "frontmatter"
)

const rules = `A feature file that breaks one of these rules makes the whole map unreadable,
also to the review of your own PR:
- it starts with a frontmatter block between %s lines with the keys name and paths, and no other frontmatter key;
- it has a name of its own: no two files of features/ declare the same one;
- paths lists at most %d paths or globs, and at least one;
- each entry is a valid repo-relative glob ("*" stays in one directory, "**" spans directories): not empty or
  absolute, no ".." segment, no control character, no drive prefix, no backslash except to escape [ ] * ?.
At the limit, use wider globs or a second feature file with a name of its own. No command checks the files of your
worktree, so check each one against these rules before you push.`

// Feature is one file of the feature map.
type Feature struct {
	// Name identifies the feature; unique within the map.
	Name string
	// File is the repo-relative path of the feature's Markdown file.
	File string
	// Paths are the scope globs of the code the feature covers.
	Paths []string
	// Body is the Markdown after the frontmatter.
	Body string
}

type header struct {
	Name  string   `yaml:"name"`
	Paths []string `yaml:"paths"`
}

// Rules tells a worker that writes feature files what Load accepts.
func Rules() string { return fmt.Sprintf(rules, fenceLine, pathglob.MaxPaths) }

// Load parses every *.md file directly in fsys, in name order. dir is the repo-relative path of fsys's root and
// prefixes Feature.File. A file with unknown frontmatter keys, no name or no valid paths is ErrInvalid, a
// repeated name ErrDuplicate, an unreadable directory or file ErrUnreadable.
func Load(fsys fs.FS, dir string) ([]Feature, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("%w: feature dir %s: %w; check that the skill has a features/ directory", ErrUnreadable, dir, err)
	}
	var out []Feature
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != fileExt {
			continue
		}
		file := path.Join(dir, e.Name())
		raw, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("%w: feature file %s: %w; check its permissions", ErrUnreadable, file, err)
		}
		f, err := parse(file, raw)
		if err != nil {
			return nil, err
		}
		if first, dup := seen[f.Name]; dup {
			return nil, fmt.Errorf("%w: name %q in %s and %s; give each feature file its own name", ErrDuplicate, f.Name, first, file)
		}
		seen[f.Name] = file
		out = append(out, f)
	}
	return out, nil
}

func parse(file string, raw []byte) (Feature, error) {
	head, body, ok := split(raw)
	if !ok {
		return Feature{}, fmt.Errorf("%w: %s has no %s block; start the file with %s, name and paths", ErrInvalid, file, frontmatter, fenceLine)
	}
	var h header
	dec := yaml.NewDecoder(bytes.NewReader(head))
	dec.KnownFields(true)
	if err := dec.Decode(&h); err != nil {
		return Feature{}, fmt.Errorf("%w: %s %s: %w; allowed keys are name and paths", ErrInvalid, file, frontmatter, err)
	}
	if strings.TrimSpace(h.Name) == "" {
		return Feature{}, fmt.Errorf("%w: %s key name is empty; set the feature's name", ErrInvalid, file)
	}
	if len(h.Paths) == 0 {
		return Feature{}, fmt.Errorf("%w: %s key paths is empty; list the globs the feature covers", ErrInvalid, file)
	}
	if err := scope.Validate(h.Paths); err != nil {
		return Feature{}, fmt.Errorf("%w: %s key paths: %w", ErrInvalid, file, err)
	}
	return Feature{Name: h.Name, File: file, Paths: h.Paths, Body: body}, nil
}

// split cuts a leading "---" fenced block off raw.
func split(raw []byte) (head []byte, body string, ok bool) {
	s := strings.ReplaceAll(string(raw), "\r\n", "\n")
	rest, found := strings.CutPrefix(s, fenceLine+"\n")
	if !found {
		return nil, "", false
	}
	if rest2, empty := strings.CutPrefix(rest, fenceLine+"\n"); empty {
		return nil, rest2, true
	}
	h, b, found := strings.Cut(rest, "\n"+fenceLine+"\n")
	if !found {
		if h, found = strings.CutSuffix(rest, "\n"+fenceLine); !found {
			return nil, "", false
		}
	}
	return []byte(h), b, true
}

// Mode is what a diff asks of the verify run.
type Mode string

// The modes of a Selection.
const (
	// Run drives the selected features.
	Run Mode = "run"
	// Skip is a docs-only diff: no run (status success, "docs only").
	Skip Mode = "skip"
	// Exempt is a diff that only touches the verify skill: no run (status success, "bootstrap").
	Exempt Mode = "exempt"
)

// Selection is the verify work a diff needs.
type Selection struct {
	Mode     Mode
	Features []Feature
}

// Select maps files to features. A diff only under the verify skill is Exempt, a docs-only diff Skip. Otherwise
// the features whose paths match a changed file run, in map order; a code file that matches no feature (or no
// files at all) means unclear, so every feature runs.
func Select(files []string, features []Feature) Selection {
	if len(files) > 0 && !slices.ContainsFunc(files, func(f string) bool { return !scope.Match(exemptGlob, f) }) {
		return Selection{Mode: Exempt}
	}
	if gate.DocsOnly(files) {
		return Selection{Mode: Skip}
	}
	if len(files) == 0 || len(Unmapped(files, features)) > 0 {
		return Selection{Mode: Run, Features: features}
	}
	return Selection{Mode: Run, Features: touched(files, features)}
}

// Unmapped lists the code files that match no feature's paths, in input order; docs and skill files never count.
func Unmapped(files []string, features []Feature) []string {
	var out []string
	for _, f := range files {
		if !gate.DocsOnly([]string{f}) && !scope.Match(exemptGlob, f) && !slices.ContainsFunc(features, func(ft Feature) bool { return covers(ft, f) }) {
			out = append(out, f)
		}
	}
	return out
}

// TouchedWithoutUpdate returns the features whose paths match a changed file while no file of the feature map
// changed, for the maintenance check; nil when the map changed too.
func TouchedWithoutUpdate(files []string, features []Feature) []Feature {
	for _, ft := range features {
		if slices.Contains(files, ft.File) {
			return nil
		}
	}
	return touched(files, features)
}

func touched(files []string, features []Feature) []Feature {
	var out []Feature
	for _, ft := range features {
		if slices.ContainsFunc(files, func(f string) bool { return covers(ft, f) }) {
			out = append(out, ft)
		}
	}
	return out
}

// CoversAny reports whether a feature's paths match at least one of files.
func (f Feature) CoversAny(files []string) bool {
	return slices.ContainsFunc(files, func(file string) bool { return covers(f, file) })
}

func covers(ft Feature, file string) bool {
	return slices.ContainsFunc(ft.Paths, func(p string) bool { return scope.Match(p, file) })
}
