package review

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Reasons a Test-First trailer may give, which fanind proves from the PR diff (SCENARIOS OC-74).
const (
	reasonPureMove   = "pure move"
	reasonConfigOnly = "config only"
)

const (
	trailerKey   = "Test-First:"
	trailerNone  = "none"
	schemaSuffix = ".schema.json"
	workflowDir  = "workflows"
	devNull      = "/dev/null"
)

// configExts are the extensions a config-only PR may change as source.
var configExts = []string{".yml", ".yaml", ".toml", ".ini", ".json"}

// metaHeaders mark a file change that is no change of lines.
var metaHeaders = []string{"old mode ", "new mode ", "copy from ", "copy to ", "Binary files ", "GIT binary patch"}

// trailer is the Test-First line of a commit message.
type trailer struct {
	sha, reason string
	// formed is false when the line is no `none (<reason>)`; reason then holds all of it.
	formed bool
}

// exemption reads the Test-First trailers of the PR's own commits and proves the first accepted reason from the diff
// against the merge base: the verdict and the note for the reason, orderBroken without a note when no commit has one.
func (r *Reviewer) exemption(ctx context.Context, dir, base, head string) (verdict, note string, err error) {
	out, err := r.gitOut(ctx, dir, "log", "--reverse", "--first-parent", "--no-merges", "--format="+commitMark+"%H%n%B",
		remote+"/"+base+".."+head)
	if err != nil {
		return "", "", fmt.Errorf("review: the commit messages of %s for the Test-First trailer: %w", short(head), err)
	}
	trailers := parseTrailers(out)
	if len(trailers) == 0 {
		return orderBroken, "", nil
	}
	i := slices.IndexFunc(trailers, func(t trailer) bool {
		return t.formed && (t.reason == reasonPureMove || t.reason == reasonConfigOnly)
	})
	if i < 0 {
		return orderBroken, refused(trailers[0]), nil
	}
	t := trailers[i]
	mb, err := r.gitOut(ctx, dir, "merge-base", remote+"/"+base, head)
	if mb = strings.TrimSpace(mb); err == nil && mb == "" {
		err = fmt.Errorf("%w: git merge-base answered no commit", ErrUnreadable)
	}
	if err != nil {
		return "", "", fmt.Errorf("review: the merge base of %s and %s/%s: %w", short(head), remote, base, err)
	}
	diff, err := r.gitOut(ctx, dir, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--find-renames",
		"--unified=0", mb, head)
	if err != nil {
		return "", "", fmt.Errorf("review: the diff of %s against its merge base %s: %w", short(head), short(mb), err)
	}
	files := parseDiff(diff)
	failed := configFailure(files)
	if t.reason == reasonPureMove {
		failed, err = r.moveFailure(ctx, dir, mb, head, files)
	}
	if err != nil {
		return "", "", err
	}
	if failed != "" {
		return orderBroken, fmt.Sprintf("the trailer of %s says %s, but %s", short(t.sha), t.reason, failed), nil
	}
	return orderExempt, fmt.Sprintf("exempt by the %s %s (%s) trailer of %s, proved from the diff against the merge "+
		"base %s", trailerKey, trailerNone, t.reason, short(t.sha), short(mb)), nil
}

// refused says why a trailer is not accepted.
func refused(t trailer) string {
	if !t.formed {
		return fmt.Sprintf("the trailer %q is not accepted; write %s %s (%s) or %s %s (%s), or commit the failing "+
			"test first", trailerKey+" "+t.reason, trailerKey, trailerNone, reasonPureMove, trailerKey, trailerNone,
			reasonConfigOnly)
	}
	return fmt.Sprintf("reason %q is not accepted; use %s or %s, or commit the failing test first", t.reason,
		reasonPureMove, reasonConfigOnly)
}

// parseTrailers reads `git log --format=%x1e%H%n%B` output: every Test-First line, oldest commit first.
func parseTrailers(out string) []trailer {
	var ts []trailer
	for _, chunk := range strings.Split(out, commitMark) {
		sha, body, _ := strings.Cut(chunk, "\n")
		for _, l := range strings.Split(body, "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(l), trailerKey); ok {
				reason, formed := trailerReason(rest)
				ts = append(ts, trailer{sha: strings.TrimSpace(sha), reason: reason, formed: formed})
			}
		}
	}
	return ts
}

// trailerReason is the text in the parentheses of `none (<reason>)` and true, or the whole text and false.
func trailerReason(rest string) (string, bool) {
	rest = strings.TrimSpace(rest)
	inner, ok := strings.CutPrefix(rest, trailerNone+" (")
	if !ok || !strings.HasSuffix(inner, ")") {
		return rest, false
	}
	return strings.TrimSpace(strings.TrimSuffix(inner, ")")), true
}

// diffLine is a changed line and its number in its side of the diff.
type diffLine struct {
	num  int
	text string
}

// fileChange is one file of a -U0 diff.
type fileChange struct {
	oldPath, newPath string
	// meta is a change git shows as no line: a mode, a copy or a binary file.
	meta           bool
	removed, added []diffLine
}

// paths are the file's old and new path; a path git quotes is left out.
func (f fileChange) paths() []string {
	return slices.Compact(slices.DeleteFunc([]string{f.oldPath, f.newPath}, func(p string) bool { return p == "" }))
}

// kind is test when a path is test code, else source when one is or git quotes it.
func (f fileChange) kind() fileKind {
	ps := f.paths()
	kinds := make([]fileKind, len(ps))
	for i, p := range ps {
		kinds[i] = kindOf(p)
	}
	switch {
	case slices.Contains(kinds, kindTest):
		return kindTest
	case len(ps) == 0, slices.Contains(kinds, kindSource):
		return kindSource
	}
	return kindOther
}

// parseDiff reads `git diff --find-renames --unified=0` output.
func parseDiff(diff string) []fileChange {
	var files []fileChange
	var oldN, newN int
	inHunk := false
	for _, l := range strings.Split(diff, "\n") {
		if strings.HasPrefix(l, diffStart) {
			p := headerPath(strings.TrimPrefix(l, diffStart))
			files = append(files, fileChange{oldPath: p, newPath: p})
			inHunk = false
			continue
		}
		if len(files) == 0 {
			continue
		}
		f := &files[len(files)-1]
		switch {
		case strings.HasPrefix(l, hunkStart):
			inHunk = true
			oldN, newN = hunkStarts(l)
		case inHunk && strings.HasPrefix(l, "-"):
			f.removed = append(f.removed, diffLine{oldN, l[1:]})
			oldN++
		case inHunk && strings.HasPrefix(l, "+"):
			f.added = append(f.added, diffLine{newN, l[1:]})
			newN++
		case inHunk:
		case strings.HasPrefix(l, "--- "):
			f.oldPath = sidePath(strings.TrimPrefix(l, "--- "), "a/")
		case strings.HasPrefix(l, "+++ "):
			f.newPath = sidePath(strings.TrimPrefix(l, "+++ "), "b/")
		case strings.HasPrefix(l, "rename from "):
			f.oldPath = strings.TrimPrefix(l, "rename from ")
		case strings.HasPrefix(l, "rename to "):
			f.newPath = strings.TrimPrefix(l, "rename to ")
		case slices.ContainsFunc(metaHeaders, func(h string) bool { return strings.HasPrefix(l, h) }):
			f.meta = true
		}
	}
	return files
}

// headerPath is the path of `a/<p> b/<p>`, empty when the two differ or git quotes them.
func headerPath(s string) string {
	if len(s)%2 == 0 || !strings.HasPrefix(s, "a/") {
		return ""
	}
	a, b := s[:len(s)/2], s[len(s)/2+1:]
	if !strings.HasPrefix(b, "b/") || a[2:] != b[2:] {
		return ""
	}
	return a[2:]
}

// sidePath is the path of a ---/+++ line; /dev/null keeps the header's path.
func sidePath(s, prefix string) string {
	s = strings.TrimSuffix(s, "\t") // git closes a path with a space with a tab
	if s == devNull {
		return ""
	}
	p, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return ""
	}
	return p
}

// hunkStarts reads the first old and new line numbers of `@@ -a[,b] +c[,d] @@`.
func hunkStarts(l string) (oldStart, newStart int) {
	fs := strings.Fields(l)
	if len(fs) < 3 {
		return 0, 0
	}
	num := func(s string) int {
		n, err := strconv.Atoi(strings.SplitN(s[1:], ",", 2)[0])
		if err != nil {
			return 0 // no line 0, so a malformed number drops no line
		}
		return n
	}
	return num(fs[1]), num(fs[2])
}

// configFailure says why the files are no config-only change, empty when they are.
func configFailure(files []fileChange) string {
	for _, f := range files {
		switch f.kind() {
		case kindTest:
			return "test file " + strings.Join(f.paths(), " -> ") + " changes"
		case kindSource:
			if why := notConfig(f.paths()); why != "" {
				return why
			}
		}
	}
	return ""
}

func notConfig(paths []string) string {
	if len(paths) == 0 {
		return "a file with a quoted path changes"
	}
	for _, p := range paths {
		segs := strings.Split(p, "/")
		switch {
		case !slices.Contains(configExts, path.Ext(p)):
			return p + " is no config file"
		case strings.HasSuffix(p, schemaSuffix):
			return p + " is a schema"
		case slices.Contains(segs[:len(segs)-1], workflowDir):
			return p + " is a workflow"
		}
	}
	return ""
}

// moveFailure says why the files are no pure move, empty when they are: no test file changes but by a rename, and
// the removed source lines equal the added ones as a multiset.
func (r *Reviewer) moveFailure(ctx context.Context, dir, base, head string, files []fileChange) (string, error) {
	if why := changeFailure(files); why != "" {
		return why, nil
	}
	count := map[string]int{}
	kept := make([][2][]string, len(files))
	var removedImps, addedImps []goImport
	for i, f := range files {
		if f.kind() != kindSource {
			continue
		}
		removed, imps, err := r.movedLines(ctx, dir, base, f.oldPath, f.removed)
		if err != nil {
			return "", err
		}
		removedImps = append(removedImps, imps...)
		added, imps, err := r.movedLines(ctx, dir, head, f.newPath, f.added)
		if err != nil {
			return "", err
		}
		addedImps = append(addedImps, imps...)
		for _, l := range removed {
			count[l]--
		}
		for _, l := range added {
			count[l]++
		}
		kept[i] = [2][]string{removed, added}
	}
	if why := lineFailure(files, kept, count); why != "" {
		return why, nil
	}
	return importFailure(removedImps, addedImps), nil
}

// importFailure names an added import path that takes the name of a removed one, neither moved elsewhere.
func importFailure(removed, added []goImport) string {
	paths := func(is []goImport) map[string]bool {
		m := map[string]bool{}
		for _, i := range is {
			m[i.path] = true
		}
		return m
	}
	removedPaths, addedPaths := paths(removed), paths(added)
	for _, a := range added {
		if removedPaths[a.path] {
			continue
		}
		for _, r := range removed {
			if r.name == a.name && !addedPaths[r.path] {
				return fmt.Sprintf("%s imports %q in place of %q", a.file, a.path, r.path)
			}
		}
	}
	return ""
}

// changeFailure names a change no pure move makes: a test file changed but by a rename, a quoted path, a mode or a
// binary source file.
func changeFailure(files []fileChange) string {
	for _, f := range files {
		ps := f.paths()
		switch {
		case renamedAcross(f):
			return f.oldPath + " is renamed to " + f.newPath + ", another kind or extension"
		case f.kind() == kindTest && (f.meta || len(f.removed)+len(f.added) > 0 || f.oldPath == f.newPath):
			return "test file " + strings.Join(ps, " -> ") + " changes"
		case f.kind() == kindSource && len(ps) == 0:
			return "a file with a quoted path changes"
		case f.kind() == kindSource && f.meta:
			return ps[len(ps)-1] + " changes its mode or is binary"
		}
	}
	return ""
}

// renamedAcross is a rename of source or test code to another kind or extension.
func renamedAcross(f fileChange) bool {
	if f.oldPath == "" || f.newPath == "" || f.oldPath == f.newPath {
		return false
	}
	from, to := kindOf(f.oldPath), kindOf(f.newPath)
	return (from != kindOther || to != kindOther) && (from != to || path.Ext(f.oldPath) != path.Ext(f.newPath))
}

// lineFailure names the first file, in diff order, with a removed line not added or an added line not removed.
func lineFailure(files []fileChange, kept [][2][]string, count map[string]int) string {
	for i, f := range files {
		for _, l := range kept[i][0] {
			if count[l] < 0 {
				return fmt.Sprintf("%s removes a line that was not added: %q", f.oldPath, l)
			}
		}
		for _, l := range kept[i][1] {
			if count[l] > 0 {
				return fmt.Sprintf("%s adds a line that was not removed: %q", f.newPath, l)
			}
		}
	}
	return ""
}

// movedLines are the lines trimmed, without blank lines and, in a Go file read at rev, without the package clause and
// the import declarations but for blank and dot imports; and the named imports on the dropped lines.
func (r *Reviewer) movedLines(ctx context.Context, dir, rev, file string, lines []diffLine) ([]string, []goImport,
	error) {
	if len(lines) == 0 {
		return nil, nil, nil
	}
	var h goHeader
	if path.Ext(file) == goExt {
		src, err := r.gitOut(ctx, dir, "cat-file", "blob", rev+":"+file)
		if err != nil {
			return nil, nil, fmt.Errorf("review: %s at %s for the pure move: %w", file, short(rev), err)
		}
		h = goHeaderOf(file, src)
	}
	var out []string
	var imps []goImport
	for _, l := range lines {
		t := strings.TrimSpace(l.text)
		switch canon, ok := h.kept[l.num]; {
		case ok:
			out = append(out, canon)
		case h.dropped[l.num]:
			imps = append(imps, h.imports[l.num]...)
		case t != "":
			out = append(out, t)
		}
	}
	return out, imps, nil
}

// goImport is a named import of a Go file: its alias or the last element of its path.
type goImport struct {
	file, name, path string
}

// goHeader is what the package clause and the import declarations make of the lines of a Go source.
type goHeader struct {
	dropped map[int]bool
	// kept are the lines of blank and dot imports, each written as a one-line import.
	kept    map[int]string
	imports map[int][]goImport
}

// goHeaderOf reads the header lines of a Go source; none when it does not parse.
func goHeaderOf(file, src string) goHeader {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ImportsOnly)
	if err != nil {
		return goHeader{}
	}
	h := goHeader{dropped: map[int]bool{}, kept: map[int]string{}, imports: map[int][]goImport{}}
	mark := func(from, to token.Pos) {
		for n := fset.Position(from).Line; n <= fset.Position(to).Line; n++ {
			h.dropped[n] = true
		}
	}
	mark(f.Package, f.Name.End())
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			mark(g.Pos(), g.End())
		}
	}
	for _, spec := range f.Imports {
		n := fset.Position(spec.Pos()).Line
		p := strings.Trim(spec.Path.Value, "`\"")
		name := path.Base(p)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "_" || name == "." {
			h.kept[n] = strings.TrimPrefix(h.kept[n]+"; ", "; ") + "import " + name + " " + spec.Path.Value
			continue
		}
		h.imports[n] = append(h.imports[n], goImport{file: file, name: name, path: p})
	}
	return h
}
