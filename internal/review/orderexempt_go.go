package review

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strings"
)

// directivePrefixes start a comment that is a directive to the toolchain, not prose.
var directivePrefixes = []string{"//go:", "//line ", "/*line ", "//export "}

// unitKind is what a line range of a Go file holds.
type unitKind int

const (
	unitPackage unitKind = iota
	unitImport
	unitDecl // a func, method, type or const declaration with its doc
	unitVar
	unitComment // a comment outside every declaration
)

// unit is the line range of one part of a Go file.
type unit struct {
	kind unitKind
	// start is the first line after a doc comment.
	from, start, to int
	decl            ast.Decl
}

func (u unit) holds(n int) bool { return u.from <= n && n <= u.to }

// sideOf names one side of a changed Go file: its path, the diff entry and how it changes.
type sideOf struct {
	file                 string
	id                   int
	added, kept, renamed bool
}

// fileSide is what a side of a Go file imports, and whether it removes or adds whole declarations.
type fileSide struct {
	sideOf
	build          string
	units          bool
	pairs, changed []string
	builtin        string // the first Go built-in a selector may be on, which an import may shadow
}

// declUse is a declaration a side removes or adds whole, its file's imports and those the declaration may use.
type declUse struct {
	file, first, key string
	added            bool
	pairs, needs     []string
}

// moveProof gathers what the sides of a pure move remove and add.
type moveProof struct {
	pkg   string
	decls map[string]int
	uses  []declUse
	sides []fileSide
}

// provePureMove says why the diff is no pure move (SCENARIOS OC-74, OC-75), empty only when every rule held: only Go
// files that are no tests change, all in one directory and package; what moves are whole func, method, type and const
// declarations, byte for byte; besides them only blank lines and the import lines the move needs change; and no
// touched file holds a directive, a cgo preamble or func init, nor changes a package var or a blank or dot import.
func (r *Reviewer) provePureMove(ctx context.Context, dir, base, head string, files []fileChange) (string, error) {
	if why := entriesFailure(files); why != "" {
		return why, nil
	}
	p := &moveProof{decls: map[string]int{}}
	for i, f := range files {
		if why, err := r.readSides(ctx, p, dir, base, head, i, f); why != "" || err != nil {
			return why, err
		}
	}
	if why := p.balance(); why != "" {
		return why, nil
	}
	if why := p.importFailure(); why != "" {
		return why, nil
	}
	return "", nil
}

// entriesFailure names the first diff entry no pure move makes, or the directories when the move spans several.
func entriesFailure(files []fileChange) string {
	var dirs []string
	for _, f := range files {
		if why := entryFailure(f); why != "" {
			return why
		}
		if d := path.Dir(f.paths()[0]); f.kind() == kindSource && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) > 1 {
		return "the move spans more than one directory: " + strings.Join(dirs, ", ")
	}
	return ""
}

// readSides reads and checks every side a Go source file has: the base of a kept or deleted file, the head of a kept
// or added one, also without changed lines.
func (r *Reviewer) readSides(ctx context.Context, p *moveProof, dir, base, head string, i int, f fileChange) (string,
	error) {
	if f.kind() != kindSource {
		return "", nil
	}
	kept := f.oldPath != "" && f.newPath != ""
	for _, s := range []struct {
		rev   string
		side  sideOf
		lines []diffLine
	}{
		{base, sideOf{file: f.oldPath, id: i, kept: kept}, f.removed},
		{head, sideOf{file: f.newPath, id: i, added: true, kept: kept, renamed: kept && f.oldPath != f.newPath}, f.added},
	} {
		if s.side.file == "" {
			continue
		}
		src, err := r.gitOut(ctx, dir, noReplaceObjects, "cat-file", "blob", s.rev+":"+s.side.file)
		if err != nil {
			return "", fmt.Errorf("review: %s at %s for the pure move: %w", s.side.file, short(s.rev), err)
		}
		if why := p.side(s.side, src, s.lines); why != "" {
			return why, nil
		}
	}
	return "", nil
}

// entryFailure names a diff entry no pure move makes: a quoted path, a test, a file that is no Go, a mode or binary
// change, or a rename to another directory or build. Files that are no source, such as docs, do not count.
func entryFailure(f fileChange) string {
	ps := f.paths()
	switch {
	case f.quoted || len(ps) == 0:
		return "a file with a path git quotes changes"
	case f.kind() == kindOther:
		return ""
	case f.kind() == kindTest:
		return "test file " + strings.Join(ps, " -> ") + " changes"
	case slices.ContainsFunc(ps, func(p string) bool { return path.Ext(p) != goExt }):
		return ps[len(ps)-1] + " changes, and a pure move changes Go files only"
	case f.stray:
		return ps[len(ps)-1] + ": its diff holds a line that is no change"
	case f.meta:
		return ps[len(ps)-1] + " changes its mode or is binary"
	case len(ps) == 2 && path.Dir(ps[0]) != path.Dir(ps[1]):
		return ps[0] + " is renamed to " + ps[1] + ", another directory"
	case len(ps) == 2 && buildKey(ps[0]) != buildKey(ps[1]):
		return ps[0] + " is renamed to " + ps[1] + ", which changes its build"
	}
	return ""
}

// side reads one side of a changed Go file: why it is no pure move, empty when its changed lines are whole
// declarations, blank lines, import lines or, in a file only one side has, the package clause.
func (p *moveProof) side(s sideOf, src string, lines []diffLine) string {
	file := s.file
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.ParseComments)
	if err != nil {
		return file + " does not parse"
	}
	if why := fileFailure(f); why != "" {
		return file + why
	}
	if p.pkg == "" {
		p.pkg = f.Name.Name
	}
	if f.Name.Name != p.pkg {
		return fmt.Sprintf("%s declares package %s, not %s", file, f.Name.Name, p.pkg)
	}
	lineOf := func(pos token.Pos) int { return fset.PositionFor(pos, false).Line }
	text := strings.Split(src, "\n")
	units := fileUnits(fset, f)
	if i := slices.IndexFunc(units, func(u unit) bool { return s.renamed && u.kind == unitVar }); i >= 0 {
		return fmt.Sprintf("%s is renamed and holds the package var %q", file, strings.TrimSpace(text[units[i].start-1]))
	}
	changed := map[int]bool{}
	for _, l := range lines {
		changed[l.num] = true
	}
	fs := fileSide{sideOf: s, build: buildKey(file)}
	if why := fs.imports(f, func(pos token.Pos) bool { return changed[lineOf(pos)] }); why != "" {
		return why
	}
	bases := selectorBases(f)
	if i := slices.IndexFunc(bases, func(n string) bool { return slices.Contains(builtins, n) }); i >= 0 {
		fs.builtin = bases[i]
	}
	for _, l := range lines {
		if why := lineFailure(s, units, l, text); why != "" {
			return why
		}
	}
	before := len(p.uses)
	for _, u := range units {
		if why := p.declSide(fs, u, text, changed); why != "" {
			return why
		}
	}
	fs.units = len(p.uses) > before
	p.sides = append(p.sides, fs)
	return ""
}

// fileFailure is what no touched file may hold: a directive, a cgo preamble or func init.
func fileFailure(f *ast.File) string {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if slices.ContainsFunc(directivePrefixes, func(d string) bool { return strings.HasPrefix(c.Text, d) }) ||
				strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(c.Text, "//")), "+build") {
				return fmt.Sprintf(" holds the directive %q", c.Text)
			}
		}
	}
	for _, spec := range f.Imports {
		if spec.Path.Value == `"C"` {
			return ` imports "C", whose preamble is code`
		}
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "init" {
			return " holds func init"
		}
	}
	return ""
}

// lineFailure names a changed line outside a whole declaration, a blank line and an import line: a comment, the
// package clause of a kept file, a package var, or a line two units share.
func lineFailure(s sideOf, units []unit, l diffLine, text []string) string {
	owners := slices.DeleteFunc(slices.Clone(units), func(u unit) bool { return !u.holds(l.num) })
	first := func(u unit) string { return strings.TrimSpace(text[u.start-1]) }
	if i := slices.IndexFunc(owners, func(u unit) bool { return u.kind == unitComment }); i >= 0 {
		return fmt.Sprintf("%s changes the comment %q outside the declarations that move", s.file, first(owners[i]))
	}
	switch {
	case len(owners) > 1:
		return fmt.Sprintf("%s line %d holds more than one declaration", s.file, l.num)
	case len(owners) == 0 && strings.TrimSpace(l.text) != "":
		return fmt.Sprintf("%s changes a line outside any declaration: %q", s.file, strings.TrimSpace(l.text))
	case len(owners) == 0:
		return ""
	}
	switch owners[0].kind {
	case unitPackage:
		if s.kept {
			return s.file + " changes its package clause"
		}
	case unitVar:
		return fmt.Sprintf("%s adds, removes, moves or changes the package var %q", s.file, first(owners[0]))
	}
	return ""
}

// declSide counts a declaration the side changes, which it must change whole.
func (p *moveProof) declSide(fs fileSide, u unit, text []string, changed map[int]bool) string {
	if u.kind != unitDecl || !slices.ContainsFunc(lineRange(u), func(n int) bool { return changed[n] }) {
		return ""
	}
	body := make([]string, 0, u.to-u.from+1)
	for _, n := range lineRange(u) {
		if !changed[n] {
			return fmt.Sprintf("%s changes part of %q", fs.file, strings.TrimSpace(text[u.start-1]))
		}
		body = append(body, text[n-1])
	}
	key := fs.build + "\x00" + strings.Join(body, "\n")
	p.uses = append(p.uses, declUse{file: fs.file, first: strings.TrimSpace(text[u.start-1]), key: key, added: fs.added,
		pairs: fs.pairs, needs: needs(u.decl, fs.pairs)})
	if fs.added {
		p.decls[key]++
	} else {
		p.decls[key]--
	}
	return ""
}

// balance names the first declaration one side has more often than the other.
func (p *moveProof) balance() string {
	for _, u := range p.uses {
		switch c := p.decls[u.key]; {
		case c < 0 && !u.added:
			return fmt.Sprintf("%s removes %q, which is not added byte for byte in a file of the same build", u.file,
				u.first)
		case c > 0 && u.added:
			return fmt.Sprintf("%s adds %q, which was not removed byte for byte from a file of the same build",
				u.file, u.first)
		}
	}
	return ""
}

// fileUnits are the package clause, the import declarations, every other top-level declaration with its doc, and
// every comment outside those.
func fileUnits(fset *token.FileSet, f *ast.File) []unit {
	lineOf := func(pos token.Pos) int { return fset.PositionFor(pos, false).Line }
	units := []unit{{kind: unitPackage, from: lineOf(f.Package), start: lineOf(f.Package), to: lineOf(f.Name.End())}}
	for _, d := range f.Decls {
		u := unit{kind: unitDecl, from: lineOf(d.Pos()), start: lineOf(d.Pos()), to: lineOf(d.End()), decl: d}
		g, isGen := d.(*ast.GenDecl)
		switch {
		case isGen && g.Tok == token.IMPORT:
			u.kind = unitImport
		case isGen && g.Tok == token.VAR:
			u.kind = unitVar
		}
		if doc := declDoc(d); doc != nil && u.kind != unitImport {
			u.from = lineOf(doc.Pos())
		}
		units = append(units, u)
	}
	for _, g := range f.Comments {
		c := unit{kind: unitComment, from: lineOf(g.Pos()), start: lineOf(g.Pos()), to: lineOf(g.End())}
		if !slices.ContainsFunc(units, func(u unit) bool {
			return (u.kind == unitDecl || u.kind == unitVar) && u.holds(c.from)
		}) {
			units = append(units, c)
		}
	}
	return units
}

func declDoc(d ast.Decl) *ast.CommentGroup {
	switch d := d.(type) {
	case *ast.FuncDecl:
		return d.Doc
	case *ast.GenDecl:
		return d.Doc
	}
	return nil
}

func lineRange(u unit) []int {
	ns := make([]int, 0, u.to-u.from+1)
	for n := u.from; n <= u.to; n++ {
		ns = append(ns, n)
	}
	return ns
}
