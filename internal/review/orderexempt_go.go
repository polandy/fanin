package review

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// goOS and goArch are the file name suffixes go/build matches against the target.
var (
	goOS = []string{"aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "js", "linux",
		"nacl", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows", "zos"}
	goArch = []string{"386", "amd64", "amd64p32", "arm", "armbe", "arm64", "arm64be", "loong64", "mips", "mipsle",
		"mips64", "mips64le", "mips64p32", "mips64p32le", "ppc", "ppc64", "ppc64le", "riscv", "riscv64", "s390",
		"s390x", "sparc", "sparc64", "wasm"}
	majorElem   = regexp.MustCompile(`^v[0-9]+$`)
	gopkgSuffix = regexp.MustCompile(`\.v[0-9]+$`)
)

const ignoredBuild = "ignored"

// buildKey is what decides whether the toolchain builds a path: an ignored segment (`_x`, `.x`, `testdata`), and for
// a Go file its GOOS and GOARCH name suffixes before the first dot.
func buildKey(p string) string {
	for _, s := range strings.Split(p, "/") {
		if strings.HasPrefix(s, "_") || strings.HasPrefix(s, ".") || s == "testdata" {
			return ignoredBuild
		}
	}
	if path.Ext(p) != goExt {
		return ""
	}
	stem, _, _ := strings.Cut(path.Base(p), ".") // go/build reads the suffix before the first dot
	parts := strings.Split(strings.TrimSuffix(stem, "_test"), "_")
	var tags []string
	for i := len(parts) - 1; i > 0 && (slices.Contains(goOS, parts[i]) || slices.Contains(goArch, parts[i])); i-- {
		tags = append(tags, parts[i])
	}
	return strings.Join(tags, "_")
}

// importName is the package name an import path gives by convention: its last element without a `/vN` element, a
// `.vN` suffix or a `go-` prefix.
func importName(p string) string {
	elems := strings.Split(p, "/")
	name := elems[len(elems)-1]
	if len(elems) > 1 && majorElem.MatchString(name) {
		name = elems[len(elems)-2]
	}
	return strings.TrimPrefix(gopkgSuffix.ReplaceAllString(name, ""), "go-")
}

// moveProof gathers the Go declarations and imports a pure move removes and adds.
type moveProof struct {
	decls  map[string]int
	uses   []declUse
	blanks map[string]int
	blank  []blankUse
	names  map[string]string
	sides  []fileSide
}

// sideOf names one side of a changed Go file: its path, the old path of a rename, the diff entry and how it changes.
type sideOf struct {
	file, from           string
	id                   int
	added, kept, renamed bool
}

// fileSide is what a side of a Go file imports, and whether it removes or adds whole units.
type fileSide struct {
	sideOf
	group          string
	units          bool
	pairs, changed []string
}

// declUse is a top-level declaration a side of the diff removes or adds whole.
type declUse struct {
	file, first, key string
	added            bool
}

// blankUse is a blank import on a changed line.
type blankUse struct{ dir, path, key string }

// unit is the line range of the package clause, an import declaration, another top-level declaration or a comment
// outside every such declaration.
type unit struct {
	// start is the declaration's first line after its doc.
	from, start, to int
	decl            ast.Decl
	// whole units are compared as their exact text; comment units own their lines before any other unit.
	whole, comment bool
}

func (u unit) holds(n int) bool { return u.from <= n && n <= u.to }

func newMoveProof() *moveProof {
	return &moveProof{decls: map[string]int{}, blanks: map[string]int{}, names: map[string]string{}}
}

// side reads one side of a changed Go file: why it is no pure move, empty when its changed lines are whole
// declarations and comments, import declarations or the package clause, and none lies above the package clause of a
// file that both sides keep.
func (p *moveProof) side(s sideOf, src string, lines []diffLine) string {
	file := s.file
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return file + " does not parse"
	}
	if lineDirective(f) {
		return file + " has a //line directive"
	}
	lineOf := func(pos token.Pos) int { return fset.PositionFor(pos, false).Line }
	text := strings.Split(src, "\n")
	changed := map[int]bool{}
	for _, l := range lines {
		changed[l.num] = true
	}
	fs := fileSide{sideOf: s, group: path.Dir(file) + "\x00" + buildKey(file) + "\x00" + constraint(f)}
	if why := p.imports(&fs, f, func(pos token.Pos) bool { return changed[lineOf(pos)] }); why != "" {
		return why
	}
	units := fileUnits(fset, f)
	if i := slices.IndexFunc(units, func(u unit) bool { return s.renamed && orderSensitive(u.decl) }); i >= 0 {
		return fmt.Sprintf("%s is renamed to %s and holds %q, whose initialisation order is behaviour", s.from, file,
			strings.TrimSpace(lineAt(text, units[i].start)))
	}
	for _, l := range lines {
		if s.kept && l.num < lineOf(f.Package) {
			return fmt.Sprintf("%s changes %q above its package clause, which sets its build and directives", file,
				strings.TrimSpace(l.text))
		}
		if slices.ContainsFunc(units, func(u unit) bool { return u.comment && u.holds(l.num) }) {
			continue
		}
		code := slices.DeleteFunc(slices.Clone(units), func(u unit) bool { return u.comment || !u.holds(l.num) })
		switch {
		case len(code) == 0 && strings.TrimSpace(l.text) == "":
		case len(code) == 0:
			return fmt.Sprintf("%s changes a line outside any declaration: %q", file, strings.TrimSpace(l.text))
		case len(code) > 1:
			return fmt.Sprintf("%s line %d holds more than one declaration", file, l.num)
		}
	}
	before := len(p.uses)
	for _, u := range units {
		if why := p.declSide(file, fs.group, u, text, changed, s.added); why != "" {
			return why
		}
	}
	fs.units = len(p.uses) > before
	p.sides = append(p.sides, fs)
	return ""
}

// declSide counts a declaration or comment the side changes, which it must change whole.
func (p *moveProof) declSide(file, group string, u unit, text []string, changed map[int]bool, added bool) string {
	if !u.whole || !slices.ContainsFunc(lineRange(u), func(n int) bool { return changed[n] }) {
		return ""
	}
	body := make([]string, 0, u.to-u.from+1)
	for _, n := range lineRange(u) {
		if !changed[n] {
			return fmt.Sprintf("%s changes part of %q", file, strings.TrimSpace(lineAt(text, u.start)))
		}
		body = append(body, lineAt(text, n))
	}
	if orderSensitive(u.decl) {
		return fmt.Sprintf("%s moves %q, whose initialisation order is behaviour", file,
			strings.TrimSpace(lineAt(text, u.start)))
	}
	key := group + "\x00" + strings.Join(body, "\n")
	p.uses = append(p.uses, declUse{file: file, first: strings.TrimSpace(lineAt(text, u.start)), key: key, added: added})
	if added {
		p.decls[key]++
	} else {
		p.decls[key]--
	}
	return ""
}

// imports records a side's imports: a dot import fails, a blank one on a changed line counts per package and build,
// and every named one must keep its path across the files the PR changes.
func (p *moveProof) imports(fs *fileSide, f *ast.File, changed func(token.Pos) bool) string {
	file, group, added := fs.file, fs.group, fs.added
	for _, spec := range f.Imports {
		ip := strings.Trim(spec.Path.Value, "`\"")
		name, alias := importName(ip), ""
		if spec.Name != nil {
			name, alias = spec.Name.Name, spec.Name.Name
		}
		pair := alias + " " + strconv.Quote(ip)
		fs.pairs = append(fs.pairs, pair)
		if changed(spec.Pos()) {
			fs.changed = append(fs.changed, pair)
		}
		switch {
		case name == ".":
			return file + " has a dot import"
		case name == "_" && changed(spec.Pos()):
			key := group + "\x00" + ip
			p.blank = append(p.blank, blankUse{dir: path.Dir(file), path: ip, key: key})
			if added {
				p.blanks[key]++
			} else {
				p.blanks[key]--
			}
		case name == "_":
		case p.names[name] == "":
			p.names[name] = ip
		case p.names[name] != ip:
			return fmt.Sprintf("%s imports %q in place of %q", file, ip, p.names[name])
		}
	}
	return ""
}

// failure names the first declaration or blank import that one side has more often than the other.
func (p *moveProof) failure() string {
	for _, u := range p.uses {
		switch c := p.decls[u.key]; {
		case c < 0 && !u.added:
			return fmt.Sprintf("%s removes %q, which is not added unchanged in the same package and build", u.file,
				u.first)
		case c > 0 && u.added:
			return fmt.Sprintf("%s adds %q, which was not removed unchanged in the same package and build", u.file,
				u.first)
		}
	}
	for _, b := range p.blank {
		if p.blanks[b.key] != 0 {
			return fmt.Sprintf("%s adds or removes the blank import %q", b.dir, b.path)
		}
	}
	return p.importFailure()
}

// importFailure names an import that does not move with its code: a kept file that replaces an import by another,
// a package whose declarations come out of more than one file, or a file that gains or holds an import no file its
// code moves from imports.
func (p *moveProof) importFailure() string {
	for _, h := range p.sides {
		if why := p.replaced(h); why != "" {
			return why
		}
	}
	for _, h := range p.sides {
		if !h.added || !h.units && len(h.changed) == 0 {
			continue
		}
		var from, allowed []string
		for _, b := range p.sides {
			if !b.added && b.units && b.group == h.group && !slices.Contains(from, b.file) {
				from, allowed = append(from, b.file), append(allowed, b.pairs...)
			}
		}
		if len(from) > 1 {
			return fmt.Sprintf("%s moves declarations out of more than one file: %s", path.Dir(h.file),
				strings.Join(from, ", "))
		}
		if i := slices.IndexFunc(h.pairs, func(x string) bool { return !slices.Contains(allowed, x) }); i >= 0 {
			return fmt.Sprintf("%s imports %s, which no file its code moves from imports", h.file, importPath(h.pairs[i]))
		}
	}
	return ""
}

// replaced names an import that the head side of a kept file adds in place of one its base side removes.
func (p *moveProof) replaced(h fileSide) string {
	if !h.added || !h.kept {
		return ""
	}
	for _, b := range p.sides {
		if b.added || b.id != h.id {
			continue
		}
		gone := slices.DeleteFunc(slices.Clone(b.changed), func(x string) bool { return slices.Contains(h.changed, x) })
		came := slices.DeleteFunc(slices.Clone(h.changed), func(x string) bool { return slices.Contains(b.changed, x) })
		if len(gone) > 0 && len(came) > 0 {
			return fmt.Sprintf("%s replaces the import %s by %s", h.file, importPath(gone[0]), importPath(came[0]))
		}
	}
	return ""
}

// importPath is the quoted path of an import pair.
func importPath(pair string) string {
	_, q, _ := strings.Cut(pair, " ")
	return q
}

// lineDirective is a //line or /*line comment, which moves the positions the parser reports.
func lineDirective(f *ast.File) bool {
	return slices.ContainsFunc(f.Comments, func(g *ast.CommentGroup) bool {
		return slices.ContainsFunc(g.List, func(c *ast.Comment) bool {
			return strings.HasPrefix(c.Text, "//line ") || strings.HasPrefix(c.Text, "/*line ")
		})
	})
}

// orderSensitive is func init or a package var with an initialiser that is no constant expression: moving it can
// change the order the package initialises in.
func orderSensitive(d ast.Decl) bool {
	switch d := d.(type) {
	case *ast.FuncDecl:
		return d.Recv == nil && d.Name.Name == "init"
	case *ast.GenDecl:
		return d.Tok == token.VAR && slices.ContainsFunc(d.Specs, func(s ast.Spec) bool {
			v, ok := s.(*ast.ValueSpec)
			return !ok || slices.ContainsFunc(v.Values, func(e ast.Expr) bool { return !constExpr(e) })
		})
	}
	return false
}

// constExpr is an expression of literals only, which the parser can tell is constant without types.
func constExpr(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.BasicLit:
		return true
	case *ast.ParenExpr:
		return constExpr(e.X)
	case *ast.UnaryExpr:
		return constExpr(e.X)
	case *ast.BinaryExpr:
		return constExpr(e.X) && constExpr(e.Y)
	}
	return false
}

// fileUnits are the package clause, the import declarations, every other top-level declaration with its doc, and
// every comment outside those declarations (a cgo preamble, a //go:build or //go:debug line).
func fileUnits(fset *token.FileSet, f *ast.File) []unit {
	lineOf := func(pos token.Pos) int { return fset.PositionFor(pos, false).Line }
	units := []unit{{from: lineOf(f.Package), to: lineOf(f.Name.End())}}
	for _, d := range f.Decls {
		u := unit{from: lineOf(d.Pos()), start: lineOf(d.Pos()), to: lineOf(d.End()), decl: d, whole: true}
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			u.decl, u.whole = nil, false
		} else if doc := declDoc(d); doc != nil {
			u.from = lineOf(doc.Pos())
		}
		units = append(units, u)
	}
	for _, g := range f.Comments {
		c := unit{from: lineOf(g.Pos()), start: lineOf(g.Pos()), to: lineOf(g.End()), whole: true, comment: true}
		if !slices.ContainsFunc(units, func(u unit) bool { return u.decl != nil && u.holds(c.from) }) {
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

// constraint is the file's //go:build and // +build lines.
func constraint(f *ast.File) string {
	var cs []string
	for _, g := range f.Comments {
		if g.End() >= f.Package {
			break
		}
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:build") || strings.HasPrefix(c.Text, "// +build") {
				cs = append(cs, c.Text)
			}
		}
	}
	return strings.Join(cs, "\n")
}

func lineRange(u unit) []int {
	ns := make([]int, 0, u.to-u.from+1)
	for n := u.from; n <= u.to; n++ {
		ns = append(ns, n)
	}
	return ns
}

// lineAt is line n of a source the parser read, so n lies within it.
func lineAt(text []string, n int) string { return text[n-1] }
