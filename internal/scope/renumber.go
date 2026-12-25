package scope

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
)

// RenumberedRule is RuleRenumbered naming the series and the reserved number the file moved to (SCENARIOS CH-95).
func RenumberedRule(series, number string) Rule {
	return Rule(fmt.Sprintf("%s, series %s, reserved number %s", RuleRenumbered, series, number))
}

// Renumbered maps each path of outside that renumbers a series file to its rule. Strict: the target equals its
// source except for the digits of the number; the source is an allowed file that is gone at the head (the patch's
// rename source, deleted in the diff, or absent from the base and not added); one source gives at most one target;
// neither path is protected (scope.Protected) and the target is no shared path; the number is one the task holds in
// that series. Reserved and OnBase are read only for a candidate; their errors are returned (SCENARIOS CH-95..CH-98).
func Renumbered(f Facts, outside []string, patches []forge.FilePatch) (map[string]Rule, error) {
	held := onceReserved(f.Reserved)
	targets := map[string][]string{}
	rules := map[string]Rule{}
	for _, p := range outside {
		i := slices.IndexFunc(patches, func(pt forge.FilePatch) bool { return pt.Path == p })
		if i < 0 || (!patches[i].Added && patches[i].From == "") || slices.Contains(f.Shared, p) ||
			len(Protected(f.Guard, []string{p})) > 0 {
			continue
		}
		from, rule, err := renumberRule(f, patches, patches[i], held)
		if err != nil {
			return nil, fmt.Errorf("scope: judge %s as a renumbered series file: %w; the scope cannot tell a reserved "+
				"number from a taken one", p, err)
		}
		if rule != "" {
			targets[from] = append(targets[from], p)
			rules[p] = rule
		}
	}
	out := map[string]Rule{}
	for _, ps := range targets {
		if len(ps) == 1 {
			out[ps[0]] = rules[ps[0]]
		}
	}
	return out, nil
}

// RenumberedPaths lists the paths of im that Renumbered took as in scope.
func RenumberedPaths(im []Implied) []string {
	var out []string
	for _, i := range im {
		if strings.HasPrefix(string(i.Rule), string(RuleRenumbered)) {
			out = append(out, i.Path)
		}
	}
	return out
}

// renumberRule returns the source of pt and its rule when pt renumbers an allowed file of a series that is gone at
// the head to a number held returns; "" otherwise.
func renumberRule(f Facts, patches []forge.FilePatch, pt forge.FilePatch, held func() (map[string][]int, error)) (
	string, Rule, error) {
	for _, sr := range f.Series {
		num, ok := sr.Number(pt.Path)
		if !ok {
			continue
		}
		from, ok := sourceOf(f.Allowed, sr, pt)
		if !ok || len(Inside(f.Allowed, []string{from})) == 0 || len(Protected(f.Guard, []string{from})) > 0 {
			continue
		}
		if gone, err := goneAtHead(f, patches, from); err != nil || !gone {
			return "", "", err
		}
		nums, err := held()
		if err != nil {
			return "", "", err
		}
		if n, err := strconv.Atoi(num); err == nil && slices.Contains(nums[sr.Pattern()], n) {
			return from, RenumberedRule(sr.Pattern(), num), nil
		}
	}
	return "", "", nil
}

// sourceOf returns the file of sr that pt renumbers: its rename source, or for an added file an allowed path of sr
// with the number of pt changed. The two are equal except for the digits of the number.
func sourceOf(allowed []string, sr clash.Series, pt forge.FilePatch) (string, bool) {
	if pt.From != "" {
		_, ok := sr.Number(pt.From)
		return pt.From, ok && withNumber(sr, pt.From, mustNumber(sr, pt.Path)) == pt.Path
	}
	for _, a := range allowed {
		if old, ok := sr.Number(a); ok {
			if from := withNumber(sr, pt.Path, old); from != pt.Path && len(Inside([]string{a}, []string{from})) > 0 {
				return from, true
			}
		}
	}
	return "", false
}

// goneAtHead reports whether from is no file at the head: a rename source or deleted in the diff, or absent from
// the base and not in the diff. Without OnBase a file the diff does not name counts as present.
func goneAtHead(f Facts, patches []forge.FilePatch, from string) (bool, error) {
	if slices.ContainsFunc(patches, func(pt forge.FilePatch) bool { return pt.From == from }) {
		return true, nil
	}
	if i := slices.IndexFunc(patches, func(pt forge.FilePatch) bool { return pt.Path == from }); i >= 0 {
		return patches[i].Deleted, nil
	}
	if f.OnBase == nil {
		return false, nil
	}
	onBase, err := f.OnBase(from)
	return !onBase, err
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

// MarkChanges returns patches with what the NUL-separated output of `git diff -M --name-status -z` adds: the rename
// source on each rename target, and a hunkless patch for each other changed path patches lacks, deleted or added.
func MarkChanges(patches []forge.FilePatch, nameStatus string) []forge.FilePatch {
	out := slices.Clone(patches)
	fields := strings.Split(strings.TrimSuffix(nameStatus, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		status, path, from := fields[i], fields[i+1], ""
		if strings.HasPrefix(status, renameStatus) && i+2 < len(fields) {
			from, path = path, fields[i+2]
			i++
		}
		j := slices.IndexFunc(out, func(pt forge.FilePatch) bool { return pt.Path == path })
		if j < 0 {
			out = append(out, forge.FilePatch{Path: path})
			j = len(out) - 1
		}
		out[j].From = from
		out[j].Deleted = out[j].Deleted || status == deletedStatus
		out[j].Added = out[j].Added || status == addedStatus
	}
	return out
}

// InSeries reports whether a path of paths is a file of one of series.
func InSeries(series []clash.Series, paths []string) bool {
	return slices.ContainsFunc(paths, func(p string) bool {
		return slices.ContainsFunc(series, func(sr clash.Series) bool { _, ok := sr.Number(p); return ok })
	})
}

// mustNumber returns the number p, a file of sr, carries.
func mustNumber(sr clash.Series, p string) string {
	n, _ := sr.Number(p)
	return n
}

// withNumber returns p, a file of sr, with its number replaced by num.
func withNumber(sr clash.Series, p, num string) string {
	m := regexp.MustCompile(sr.Pattern()).FindStringSubmatchIndex(p)
	return p[:m[2]] + num + p[m[3]:]
}
