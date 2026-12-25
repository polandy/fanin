package scope

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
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

// RenumberedRule is RuleRenumbered naming the series and the reserved number the file moved to (SCENARIOS CH-95).
func RenumberedRule(series, number string) Rule {
	return Rule(fmt.Sprintf("%s, series %s, reserved number %s", RuleRenumbered, series, number))
}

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
	// Read returns a repo file of the checkout; nil means none is readable. A missing file is fs.ErrNotExist.
	Read func(path string) ([]byte, error)
	// List returns the file names of a repo directory; nil means none is listable. A missing directory is fs.ErrNotExist.
	List func(dir string) ([]string, error)
	// Series are the project's numbered series; none turns the renumber rule off (SCENARIOS CH-95).
	Series []clash.Series
	// Reserved returns the numbers the task holds by series pattern; nil holds none. An error fails closed (CH-98).
	Reserved func() (map[string][]int, error)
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
// unreadable page or reservation is an error (SCENARIOS SC-21..SC-23, CH-95..CH-98). A shared path is implied exactly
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

// Renumbered maps each path of outside that renumbers a series file to its rule: the patch renames an allowed file
// of a series (git's rename detection) or adds the allowed path with only its number changed, to a number of the
// same series the task holds; never from or to a protected or guard path. Reserved is read once, only for a candidate; its error is returned (SCENARIOS CH-95..CH-98).
func Renumbered(f Facts, outside []string, patches []forge.FilePatch) (map[string]Rule, error) {
	held := onceReserved(f.Reserved)
	out := map[string]Rule{}
	protected := slices.Concat(f.Guard, WorkflowDirs, CIGuardPaths, ProtectedPaths)
	for _, p := range outside {
		i := slices.IndexFunc(patches, func(pt forge.FilePatch) bool { return pt.Path == p })
		if i < 0 || (!patches[i].Added && patches[i].From == "") || len(Inside(protected, []string{p})) > 0 {
			continue
		}
		rule, err := renumberRule(f, protected, patches[i], held)
		if err != nil {
			return nil, fmt.Errorf("scope: read the numbers the task reserved for %s: %w; the scope cannot tell a "+
				"reserved number from a taken one", p, err)
		}
		if rule != "" {
			out[p] = rule
		}
	}
	return out, nil
}

// renumberRule returns the rule of pt when it renumbers an allowed file of a series to a number held returns.
func renumberRule(f Facts, protected []string, pt forge.FilePatch, held func() (map[string][]int, error)) (Rule,
	error) {
	for _, sr := range f.Series {
		num, ok := sr.Number(pt.Path)
		if !ok || !renumbersAllowed(f.Allowed, protected, sr, pt) {
			continue
		}
		nums, err := held()
		if err != nil {
			return "", err
		}
		if n, err := strconv.Atoi(num); err == nil && slices.Contains(nums[sr.Pattern()], n) {
			return RenumberedRule(sr.Pattern(), num), nil
		}
	}
	return "", nil
}

// onceReserved returns read memoised; a nil read holds none.
func onceReserved(read func() (map[string][]int, error)) func() (map[string][]int, error) {
	var held map[string][]int
	var err error
	done := false
	return func() (map[string][]int, error) {
		if !done && read != nil {
			held, err = read()
		}
		done = true
		return held, err
	}
}

// DropRenumbered returns outside without the paths Renumbered takes as in scope (SCENARIOS CH-95).
func DropRenumbered(f Facts, outside []string, patches []forge.FilePatch) ([]string, error) {
	renumbered, err := Renumbered(f, outside, patches)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(outside), func(p string) bool { return renumbered[p] != "" }), nil
}

// MarkRenames sets From on the patches that the NUL-separated output of `git diff --name-status -z
// --diff-filter=R` names as rename targets.
func MarkRenames(patches []forge.FilePatch, nameStatus string) {
	fields := strings.Split(strings.TrimSuffix(nameStatus, "\x00"), "\x00")
	for i := 0; i+2 < len(fields); i += 3 {
		for j := range patches {
			if patches[j].Path == fields[i+2] {
				patches[j].From = fields[i+1]
			}
		}
	}
}

// InSeries reports whether a path of paths is a file of one of series.
func InSeries(series []clash.Series, paths []string) bool {
	return slices.ContainsFunc(paths, func(p string) bool {
		return slices.ContainsFunc(series, func(sr clash.Series) bool { _, ok := sr.Number(p); return ok })
	})
}

// renumbersAllowed reports whether pt comes from an allowed file of sr that is no protected path: its rename
// source, or for an added file the same path with the number of an allowed series path in place of its own. Source
// and target share the directory before the number and the extension, and the target has no directory after it.
func renumbersAllowed(allowed, protected []string, sr clash.Series, pt forge.FilePatch) bool {
	from := pt.From
	if from == "" {
		i := slices.IndexFunc(allowed, func(a string) bool {
			old, ok := sr.Number(a)
			return ok && len(Inside([]string{a}, []string{withNumber(sr, pt.Path, old)})) > 0
		})
		if i < 0 {
			return false
		}
		old, _ := sr.Number(allowed[i])
		from = withNumber(sr, pt.Path, old)
	}
	if _, ok := sr.Number(from); !ok || len(Inside(allowed, []string{from})) == 0 ||
		len(Inside(protected, []string{from})) > 0 {
		return false
	}
	dir, rest := splitNumber(sr, pt.Path)
	fromDir, _ := splitNumber(sr, from)
	return dir == fromDir && !strings.Contains(rest, "/") && path.Ext(pt.Path) == path.Ext(from)
}

// splitNumber returns the text of p, a file of sr, before its number and after it.
func splitNumber(sr clash.Series, p string) (before, after string) {
	m := regexp.MustCompile(sr.Pattern()).FindStringSubmatchIndex(p)
	return p[:m[2]], p[m[3]:]
}

// withNumber returns p, a file of sr, with its number replaced by num.
func withNumber(sr clash.Series, p, num string) string {
	before, after := splitNumber(sr, p)
	return before + num + after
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
