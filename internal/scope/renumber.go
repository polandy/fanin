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

// digits are the only characters of a series number.
const digits = "0123456789"

// RenumberedRule is RuleRenumbered naming the series and the reserved number the file moved to (SCENARIOS CH-102).
func RenumberedRule(series, number string) Rule {
	return Rule(fmt.Sprintf("%s, series %s, reserved number %s", RuleRenumbered, series, number))
}

// Renumbered maps each path of outside that renumbers a series file to its rule. One strict rule: the source is a
// exact file entry of allowed_paths that the diff deletes or renames and that the tree of the judged head (AtHead) lacks;
// the target equals it except for the digits of the number in the file name (renumbers); it is the only target of that
// source and the source the only one that fits it; neither path is protected (scope.Protected), the target is no
// shared path and its number is one the task holds in that series. Anything else stays outside. Reserved and AtHead
// are read only for a candidate; their errors are returned (SCENARIOS CH-102..CH-105).
func Renumbered(f Facts, outside []string, patches []forge.FilePatch) (map[string]Rule, error) {
	held := onceReserved(f.Reserved)
	out := map[string]Rule{}
	for _, p := range outside {
		i := slices.IndexFunc(patches, func(pt forge.FilePatch) bool { return pt.Path == p })
		if i < 0 || !creates(patches[i]) || slices.Contains(f.Shared, p) || len(Protected(f.Guard, []string{p})) > 0 {
			continue
		}
		rule, err := renumberRule(f, patches, patches[i], held)
		if err != nil {
			return nil, fmt.Errorf("scope: judge %s as a renumbered series file: %w; the scope cannot tell a reserved "+
				"number from a taken one", p, err)
		}
		if rule != "" {
			out[p] = rule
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

// renumberRule returns the rule of pt when it renumbers an allowed file of a series that is gone at the head to a
// number held returns; "" otherwise.
func renumberRule(f Facts, patches []forge.FilePatch, pt forge.FilePatch, held func() (map[string][]int, error)) (
	Rule, error) {
	for _, sr := range f.Series {
		from, ok := sourceOf(f.Allowed, sr, patches, pt)
		if !ok || len(Protected(f.Guard, []string{from})) > 0 {
			continue
		}
		if f.AtHead != nil {
			if present, err := f.AtHead(from); err != nil || present {
				return "", err
			}
		}
		nums, err := held()
		if err != nil {
			return "", err
		}
		_, num, _, _ := splitNumber(sr, pt.Path)
		if n, err := strconv.Atoi(num); err == nil && slices.Contains(nums[sr.Pattern()], n) {
			return RenumberedRule(sr.Pattern(), num), nil
		}
	}
	return "", nil
}

// sourceOf returns the file of sr that pt renumbers: the one exact file of allowed, no glob entry, that the diff
// removes and pt equals except for the number. ok is false when none or several fit, git names another rename source, or the diff has a
// second target for it.
func sourceOf(allowed []string, sr clash.Series, patches []forge.FilePatch, pt forge.FilePatch) (from string, ok bool) {
	for _, a := range allowed {
		if a == from || !exactFile(a) || !renumbers(sr, a, pt) || !removed(patches, a) {
			continue
		}
		if from != "" {
			return "", false
		}
		from = a
	}
	if from == "" {
		return "", false
	}
	targets := 0
	for _, other := range patches {
		if creates(other) && renumbers(sr, from, other) {
			targets++
		}
	}
	return from, targets == 1
}

// creates reports whether pt puts a file at a new path: an added file or a rename target.
func creates(pt forge.FilePatch) bool { return pt.Added || pt.From != "" }

// removed reports whether the diff deletes path or names it as a rename source. The diff is taken against the merge
// base, so such a file existed there; a file that never existed is not removed.
func removed(patches []forge.FilePatch, path string) bool {
	return slices.ContainsFunc(patches, func(pt forge.FilePatch) bool {
		return pt.From == path || pt.Path == path && pt.Deleted
	})
}

// renumbers reports whether pt may be from under another number of sr: same directory, prefix, suffix and zero
// padding, and no other rename source.
func renumbers(sr clash.Series, from string, pt forge.FilePatch) bool {
	if pt.From != "" && pt.From != from {
		return false
	}
	pre, old, suf, ok := splitNumber(sr, from)
	toPre, num, toSuf, toOK := splitNumber(sr, pt.Path)
	if !ok || !toOK || pre != toPre || suf != toSuf || num == old {
		return false
	}
	n, err := strconv.Atoi(num)
	return err == nil && num == fmt.Sprintf("%0*d", len(old), n)
}

// splitNumber cuts p at the number it carries in sr. ok is false unless the number is a whole run of digits in the
// file name; a number in a directory name does not count.
func splitNumber(sr clash.Series, p string) (pre, num, suf string, ok bool) {
	m := regexp.MustCompile(sr.Pattern()).FindStringSubmatchIndex(p)
	if m == nil || m[2] <= strings.LastIndex(p, "/") {
		return "", "", "", false
	}
	pre, num, suf = p[:m[2]], p[m[2]:m[3]], p[m[3]:]
	whole := strings.TrimRight(pre, digits) == pre && strings.TrimLeft(suf, digits) == suf
	return pre, num, suf, whole && num != "" && strings.Trim(num, digits) == ""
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
