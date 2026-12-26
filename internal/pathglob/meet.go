package pathglob

import (
	"path"
	"strings"
)

// segGlob are the characters that make a path segment a glob.
const segGlob = `*?[\`

// Intersects reports whether some file could match both a and b. Two glob segments are compared by their literal
// start and end only, so it errs on the side of true (SCENARIOS SC-37).
func Intersects(a, b string) bool {
	return meetSegs(strings.Split(dirGlob(a), "/"), strings.Split(dirGlob(b), "/"))
}

func meetSegs(a, b []string) bool {
	switch {
	case len(a) == 0 && len(b) == 0:
		return true
	case len(a) > 0 && a[0] == anyDirs:
		return meetSegs(a[1:], b) || len(b) > 0 && meetSegs(a, b[1:])
	case len(b) > 0 && b[0] == anyDirs:
		return meetSegs(b, a)
	case len(a) == 0 || len(b) == 0:
		return false
	}
	return meetSeg(a[0], b[0]) && meetSegs(a[1:], b[1:])
}

func meetSeg(a, b string) bool {
	if !strings.ContainsAny(a, segGlob) {
		ok, err := path.Match(b, a)
		return err != nil || ok
	}
	if !strings.ContainsAny(b, segGlob) {
		return meetSeg(b, a)
	}
	pa, pb := a[:strings.IndexAny(a, segGlob)], b[:strings.IndexAny(b, segGlob)]
	sa, sb := globEnd(a), globEnd(b)
	return (strings.HasPrefix(pa, pb) || strings.HasPrefix(pb, pa)) &&
		(strings.HasSuffix(sa, sb) || strings.HasSuffix(sb, sa))
}

// globEnd is the literal end of a glob segment; a segment with a class or an escape has none.
func globEnd(seg string) string {
	if strings.ContainsAny(seg, `[\`) {
		return ""
	}
	return seg[strings.LastIndexAny(seg, "*?")+1:]
}
