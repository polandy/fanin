package scope

import (
	"regexp"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// DescriptionFollowUp leads the list of files that only follow an in-scope package move.
const DescriptionFollowUp = "import follow-up: "

const (
	hunkPrefix = "@@"
	noEOLMark  = `\`
	probeFile  = "_.go"
	goExt      = ".go"
	marker     = "\x00."
)

var (
	importLine = regexp.MustCompile(`^\s*(?:import\s+)?(?:([\w.]+)\s+)?"([^"\s]+)"\s*$`)
	qualifier  = regexp.MustCompile(`\b(\w+)\.`)
)

// ImportFollowUps lists the files of outside whose change is limited to import lines and qualifier renames, with
// every changed import pointing to a package inside paths (SCENARIOS SC-18). A file without a readable hunk is none.
func ImportFollowUps(paths, outside []string, patches []forge.FilePatch) []string {
	byPath := make(map[string]string, len(patches))
	for _, p := range patches {
		byPath[p.Path] = p.Patch
	}
	var out []string
	for _, f := range outside {
		if strings.HasSuffix(f, goExt) && pureImportRewrite(paths, byPath[f]) {
			out = append(out, f)
		}
	}
	return out
}

func pureImportRewrite(paths []string, patch string) bool {
	var oldCode, newCode []string
	oldQ, newQ := map[string]bool{}, map[string]bool{}
	imports := 0
	for line := range strings.Lines(patch) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" || strings.HasPrefix(line, hunkPrefix) || strings.HasPrefix(line, noEOLMark) {
			continue
		}
		sign, body := line[0], line[1:]
		if sign != '+' && sign != '-' {
			continue
		}
		if strings.TrimSpace(body) == "" {
			continue
		}
		if m := importLine.FindStringSubmatch(body); m != nil {
			if !inScopePackage(paths, m[2]) {
				return false
			}
			imports++
			q := m[1]
			if q == "" {
				q = m[2][strings.LastIndex(m[2], "/")+1:]
			}
			if sign == '-' {
				oldQ[q] = true
			} else {
				newQ[q] = true
			}
			continue
		}
		if sign == '-' {
			oldCode = append(oldCode, body)
		} else {
			newCode = append(newCode, body)
		}
	}
	if imports == 0 || len(oldCode) != len(newCode) {
		return false
	}
	for i := range oldCode {
		if normalize(oldCode[i], oldQ) != normalize(newCode[i], newQ) {
			return false
		}
	}
	return true
}

// normalize masks the qualifiers of the moved packages so a renamed qualifier compares equal.
func normalize(line string, quals map[string]bool) string {
	return qualifier.ReplaceAllStringFunc(line, func(m string) string {
		if quals[strings.TrimSuffix(m, ".")] {
			return marker
		}
		return m
	})
}

// inScopePackage reports whether the import path, or a repo-relative suffix of it, is a directory inside paths.
func inScopePackage(paths []string, importPath string) bool {
	segs := strings.Split(importPath, "/")
	for i := range segs {
		probe := strings.Join(segs[i:], "/") + "/" + probeFile
		for _, p := range paths {
			if Match(p, probe) {
				return true
			}
		}
	}
	return false
}
