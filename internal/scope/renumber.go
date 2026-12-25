package scope

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/pathglob"
)

// digits are the only characters of a series number.
const digits = "0123456789"

// RenumberedRule is RuleRenumbered naming the series and the reserved number the file moved to (SCENARIOS CH-102).
func RenumberedRule(series, number string) Rule {
	return Rule(fmt.Sprintf("%s, series %s, reserved number %s", RuleRenumbered, series, number))
}

// Renumbered maps each path of outside that renumbers a series file to its rule. One strict rule: the source is a
// exact file entry of allowed_paths that the diff deletes or renames and that the tree of the judged head (AtHead)
// lacks; the target equals it except for the digits of the number in the file name (renumbers); it is the only target of that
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
// number held returns; "" otherwise. Without a head-tree reader nothing counts.
func renumberRule(f Facts, patches []forge.FilePatch, pt forge.FilePatch, held func() (map[string][]int, error)) (
	Rule, error) {
	from, sr, ok := sourceOf(f.Allowed, f.Series, patches, pt)
	if !ok || f.AtHead == nil || len(Protected(f.Guard, []string{from})) > 0 {
		return "", nil
	}
	if present, err := f.AtHead(from); err != nil || present {
		return "", err
	}
	nums, err := held()
	if err != nil {
		return "", err
	}
	_, num, _, _ := splitNumber(sr, pt.Path)
	if n, err := strconv.Atoi(num); err == nil && slices.Contains(nums[sr.Pattern()], n) {
		return RenumberedRule(sr.Pattern(), num), nil
	}
	return "", nil
}

// sourceOf returns the file pt renumbers and the series it does so in: the one pair of a literal file of allowed and
// a series in which pt equals it except for the number and the diff removes it for pt. ok is false when none or
// several pairs fit, or when the file has a second target in any series.
func sourceOf(allowed []string, series []clash.Series, patches []forge.FilePatch, pt forge.FilePatch) (
	from string, sr clash.Series, ok bool) {
	fits := 0
	for _, a := range slices.Compact(slices.Sorted(slices.Values(allowed))) {
		if !literalFile(a) || !removedFor(patches, a, pt) {
			continue
		}
		for _, s := range series {
			if renumbers(s, a, pt) {
				from, sr = a, s
				fits++
			}
		}
	}
	if fits != 1 {
		return "", clash.Series{}, false
	}
	targets := 0
	for _, other := range patches {
		if creates(other) && slices.ContainsFunc(series, func(s clash.Series) bool { return renumbers(s, from, other) }) {
			targets++
		}
	}
	return from, sr, targets == 1
}

// literalFile reports whether p is an exact file to the glob matcher: valid, no directory, and no rune that the
// matcher or the brace expansion reads as pattern syntax.
func literalFile(p string) bool {
	if p == "" || strings.HasSuffix(p, "/") || pathglob.Validate([]string{p}) != nil {
		return false
	}
	for _, r := range p {
		if r != '/' && patternRune(r) {
			return false
		}
	}
	return pathglob.Match(p, p)
}

// patternRune asks the matcher itself whether r is pattern syntax: r fails to match itself, matches another
// character, or changes the brace expansion of a path that holds it.
func patternRune(r rune) bool {
	s, probe := string(r), "x"
	if r == 'x' {
		probe = "y"
	}
	if ok, err := path.Match(s, s); err != nil || !ok {
		return true
	}
	if ok, err := path.Match(s, probe); err != nil || ok {
		return true
	}
	lit := "a" + s + "b"
	exp, ok := pathglob.ExpandBraces(lit)
	return !ok || len(exp) != 1 || exp[0] != lit
}

// creates reports whether pt puts a file at a new path: an added file or a rename target.
func creates(pt forge.FilePatch) bool { return pt.Added || pt.From != "" }

// removedFor reports whether the diff removes path for pt: pt is its rename target, or the diff deletes it. A file
// renamed to another name is no source of pt. The diff is taken against the merge base, so such a file existed there.
func removedFor(patches []forge.FilePatch, path string, pt forge.FilePatch) bool {
	if pt.From != "" {
		return pt.From == path
	}
	return slices.ContainsFunc(patches, func(o forge.FilePatch) bool { return o.Path == path && o.Deleted })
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
