package scope

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/loosen"
	"github.com/polandy/fanin/internal/pathglob"
)

// Rule names why a file outside allowed_paths counts as in scope (SCENARIOS SC-21..SC-23).
type Rule string

// The rules Resolve applies.
const (
	RuleTestSibling Rule = "test file of an allowed file"
	RuleCitedDoc    Rule = "scenario or spec page of a cited scenario ID"
	RuleRegistry    Rule = "registry fixture of an extended enum"
	RuleShared      Rule = "shared path, tightened"
	RuleRenumbered  Rule = "renumbered series file"
)

// The git --name-status letters MarkChanges reads.
const (
	renameStatus  = "R"
	deletedStatus = "D"
	addedStatus   = "A"
)

// DescriptionImplied leads the list of files that only follow from the task's own scope.
const DescriptionImplied = "implied by the task: "

const (
	scenarioDir = "docs/dev/scenarios/"
	// scenarioSep follows the ID prefix in the name of a scenario file (`LR-learning-loop.md`).
	scenarioSep = "-"
	specDir     = "docs/dev/spec/"
	goTestExt   = "_test.go"
	jsTestExt   = ".test.js"
	jsExt       = ".js"
)

// ProtectedPaths are never implied, besides the project's guard paths, WorkflowDirs and CIGuardPaths.
var ProtectedPaths = pathglob.ProtectedPaths

// Registry maps an enum to the fixtures that list each of its values: a diff that adds a value to Type in File
// implies Fixtures.
type Registry struct {
	// Type is the Go type of the enum constants.
	Type string
	// File declares the constants.
	File string
	// Fixtures list every value.
	Fixtures []string
}

// Registries is the one place that maps an enum to its fixtures (SCENARIOS SC-23).
var Registries = []Registry{{
	Type: "EventType",
	File: "internal/model/event.go",
	Fixtures: []string{"scripts/render/stream-types.json", "internal/api/testdata/snapshot.golden.json",
		"docs/dev/openapi.yaml"},
}}

var (
	scenarioID = regexp.MustCompile(`\b([A-Z][A-Z0-9]{1,3})-[0-9]+\b`)
	specLink   = regexp.MustCompile(`\]\(\.\./spec/([A-Za-z0-9_-]+\.md)`)
)

// Facts is what Resolve decides on.
type Facts struct {
	// Allowed is the task's allowed_paths.
	Allowed []string
	// Text is the task's prompt; the scenario IDs it cites imply their pages.
	Text string
	// Guard are the project's quality.guard_paths.
	Guard []string
	// Shared are the project's scope_shared_paths: any task may tighten them without owning them (SC-34).
	Shared []string
	// Advisory marks allowed_paths as a hint: PostFor counts the files outside and fails only on Held ones (SC-58, SC-65).
	Advisory bool
	// Read returns a repo file of the checkout; nil means none is readable. A missing file is fs.ErrNotExist.
	Read func(path string) ([]byte, error)
	// List returns the file names of a repo directory; nil means none is listable. A missing directory is fs.ErrNotExist.
	List func(dir string) ([]string, error)
	// Series are the project's numbered series; none turns the renumber rule off (SCENARIOS CH-106).
	Series []clash.Series
	// Reserved returns the numbers the task holds by series pattern; nil holds none. An error fails closed (CH-109).
	Reserved func() (map[string][]int, error)
	// AtHead reports whether a path is a file in the tree of the judged head, on top of the diff's rename sources and
	// deletions; nil leaves the diff alone to decide. An unreadable head is an error, never gone (CH-108, CH-109).
	AtHead func(path string) (bool, error)
}

// Implied is one file outside allowed_paths that Resolve took as in scope.
type Implied struct {
	Path string
	Rule Rule
}

// RegistryFiles lists the files whose diff Resolve reads for the Registries.
func RegistryFiles() []string {
	out := make([]string, 0, len(Registries))
	for _, r := range Registries {
		out = append(out, r.File)
	}
	return out
}

// Resolve splits outside into the files that stay outside and those the task's own scope implies: the test file of
// an allowed file, the scenario and spec page of a cited scenario ID and the fixtures of an enum the diff extends
// (patches), and a series file renumbered to a number the task reserved. A protected path is never implied; an
// unreadable page or reservation is an error (SCENARIOS SC-21..SC-23, CH-106..CH-109). A shared path is implied exactly
// when its patch tightens it (loosen.Ratchet), guard path or not (SCENARIOS SC-34, SC-35).
func Resolve(f Facts, outside []string, patches []forge.FilePatch) ([]string, []Implied, error) {
	if len(outside) == 0 {
		return nil, nil, nil
	}
	docs, err := citedDocs(f)
	if err != nil {
		return nil, nil, err
	}
	renumbered, err := Renumbered(f, outside, patches)
	if err != nil {
		return nil, nil, err
	}
	protected := slices.Concat(f.Guard, WorkflowDirs, CIGuardPaths, ProtectedPaths)
	var rest []string
	var implied []Implied
	for _, p := range outside {
		if slices.Contains(f.Shared, p) {
			if tightened(p, patches) {
				implied = append(implied, Implied{Path: p, Rule: RuleShared})
			} else {
				rest = append(rest, p)
			}
			continue
		}
		rule := ruleFor(f, p, docs, patches)
		if rule == "" {
			rule = renumbered[p]
		}
		if rule == "" || len(Inside(protected, []string{p})) > 0 {
			rest = append(rest, p)
			continue
		}
		implied = append(implied, Implied{Path: p, Rule: rule})
	}
	return rest, implied, nil
}

// DropTightened returns outside without the shared paths whose patch tightens them (SCENARIOS SC-34).
func DropTightened(shared, outside []string, patches []forge.FilePatch) []string {
	return slices.DeleteFunc(slices.Clone(outside), func(p string) bool {
		return slices.Contains(shared, p) && tightened(p, patches)
	})
}

// tightened reports whether the patch of the shared path p has no loosening finding; no patch is none.
func tightened(p string, patches []forge.FilePatch) bool {
	i := slices.IndexFunc(patches, func(pt forge.FilePatch) bool { return pt.Path == p })
	return i >= 0 && len(loosen.Ratchet(p, patches[i].Patch)) == 0
}

func ruleFor(f Facts, p string, docs []string, patches []forge.FilePatch) Rule {
	switch {
	case testedFile(p) != "" && len(Inside(f.Allowed, []string{testedFile(p)})) > 0:
		return RuleTestSibling
	case slices.Contains(docs, p):
		return RuleCitedDoc
	case extendsRegistry(p, patches):
		return RuleRegistry
	}
	return ""
}

// testedFile returns the file a Go or JS test file p tests, or "" when p is no test file.
func testedFile(p string) string {
	if s, ok := strings.CutSuffix(p, goTestExt); ok {
		return s + goExt
	}
	if s, ok := strings.CutSuffix(p, jsTestExt); ok {
		return s + jsExt
	}
	return ""
}

// citedDocs lists the scenario files (named `<PREFIX>-<area>.md`) of the IDs in f.Text and the spec page each links.
func citedDocs(f Facts) ([]string, error) {
	if f.Read == nil || f.List == nil {
		return nil, nil
	}
	names, err := f.List(strings.TrimSuffix(scenarioDir, "/"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scope: list %s for the scenario IDs of the task: %w; check the checkout", scenarioDir, err)
	}
	var out []string
	seen := map[string]bool{}
	for _, m := range scenarioID.FindAllStringSubmatch(f.Text, -1) {
		i := slices.IndexFunc(names, func(n string) bool { return strings.HasPrefix(n, m[1]+scenarioSep) })
		if i < 0 {
			continue
		}
		page := scenarioDir + names[i]
		if seen[page] {
			continue
		}
		seen[page] = true
		body, err := f.Read(page)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("scope: read %s for the scenario IDs of the task: %w; check the checkout", page, err)
		}
		if !strings.Contains(string(body), "**"+m[0]+"**") {
			continue
		}
		out = append(out, page)
		if l := specLink.FindSubmatch(body); l != nil {
			out = append(out, specDir+string(l[1]))
		}
	}
	return out, nil
}

// extendsRegistry reports whether p is a fixture of a Registry whose enum a patch adds a constant to.
func extendsRegistry(p string, patches []forge.FilePatch) bool {
	for _, r := range Registries {
		if !slices.Contains(r.Fixtures, p) {
			continue
		}
		add := regexp.MustCompile(`(?m)^\+\s*\w+\s+` + regexp.QuoteMeta(r.Type) + `\s*=\s*"`)
		for _, pt := range patches {
			if pt.Path == r.File && add.MatchString(pt.Patch) {
				return true
			}
		}
	}
	return false
}

// ListDir returns the names of the files in dir, for Facts.List; a missing dir is fs.ErrNotExist.
func ListDir(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("scope: read dir %s: %w", dir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}
