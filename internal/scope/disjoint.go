package scope

import (
	"path"
	"strings"
)

// globMeta are the bytes that start or end a wildcard in a glob segment.
const globMeta = `*?[]\`

// Disjoint reports whether no path can match an entry of a and an entry of b (see SCENARIOS SC-18). It is
// conservative: a pair it cannot tell apart overlaps, and an empty list overlaps everything.
func Disjoint(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for _, p := range a {
		for _, q := range b {
			if overlap(segments(p), segments(q)) {
				return false
			}
		}
	}
	return true
}

// segments splits pattern as Match reads it: a trailing "/" holds everything below.
func segments(pattern string) []string {
	if dir, ok := strings.CutSuffix(pattern, "/"); ok {
		pattern = dir + "/" + anyDirs
	}
	return strings.Split(pattern, "/")
}

// overlap reports whether one path could match both segment lists.
func overlap(p, q []string) bool {
	switch {
	case len(p) > 0 && p[0] == anyDirs:
		return overlap(p[1:], q) || (len(q) > 0 && overlap(p, q[1:]))
	case len(q) > 0 && q[0] == anyDirs:
		return overlap(p, q[1:]) || (len(p) > 0 && overlap(p[1:], q))
	case len(p) == 0 || len(q) == 0:
		return len(p) == len(q)
	}
	return segOverlap(p[0], q[0]) && overlap(p[1:], q[1:])
}

// segOverlap reports whether one path segment could match both glob segments.
func segOverlap(a, b string) bool {
	aLit, bLit := !hasMeta(a), !hasMeta(b)
	switch {
	case aLit && bLit:
		return unescape(a) == unescape(b)
	case aLit:
		ok, err := path.Match(b, unescape(a))
		return err != nil || ok
	case bLit:
		ok, err := path.Match(a, unescape(b))
		return err != nil || ok
	}
	ap, as := literalEnds(a)
	bp, bs := literalEnds(b)
	return (strings.HasPrefix(ap, bp) || strings.HasPrefix(bp, ap)) &&
		(strings.HasSuffix(as, bs) || strings.HasSuffix(bs, as))
}

// hasMeta reports whether seg holds a wildcard that no backslash escapes.
func hasMeta(seg string) bool {
	for i := 0; i < len(seg); i++ {
		switch seg[i] {
		case '\\':
			i++
		case '*', '?', '[', ']':
			return true
		}
	}
	return false
}

// literalEnds returns the literal text before the first and after the last wildcard or escape of seg.
func literalEnds(seg string) (prefix, suffix string) {
	return seg[:strings.IndexAny(seg, globMeta)], seg[strings.LastIndexAny(seg, globMeta)+1:]
}
