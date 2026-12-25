package review

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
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
}

// declUse is a top-level declaration a side of the diff removes or adds whole.
type declUse struct {
	file, first, key string
	added            bool
}

// blankUse is a blank import on a changed line.
type blankUse struct{ dir, path, key string }

// unit is the line range of the package clause, an import declaration or another top-level declaration.
type unit struct {
	// start is the declaration's first line after its doc.
	from, start, to int
	decl            ast.Decl
}

func newMoveProof() *moveProof {
	return &moveProof{decls: map[string]int{}, blanks: map[string]int{}, names: map[string]string{}}
}

// side reads one side of a changed Go file: why it is no pure move, empty when its changed lines are whole
// declarations, import declarations or the package clause.
func (p *moveProof) side(file, src string, lines []diffLine, added bool) string {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return file + " does not parse"
	}
	lineOf := func(pos token.Pos) int { return fset.Position(pos).Line }
	text := strings.Split(src, "\n")
	changed := map[int]bool{}
	for _, l := range lines {
		if strings.TrimSpace(l.text) != "" {
			changed[l.num] = true
		}
	}
	group := path.Dir(file) + "\x00" + buildKey(file) + "\x00" + constraint(f)
	if why := p.imports(file, group, f, func(pos token.Pos) bool { return changed[lineOf(pos)] }, added); why != "" {
		return why
	}
	units := fileUnits(fset, f)
	for _, l := range lines {
		if !changed[l.num] {
			continue
		}
		switch owners := slices.IndexFunc(units, func(u unit) bool { return u.from <= l.num && l.num <= u.to }); {
		case owners < 0:
			return fmt.Sprintf("%s changes a line outside any declaration: %q", file, strings.TrimSpace(l.text))
		case slices.ContainsFunc(units[owners+1:], func(u unit) bool { return u.from <= l.num && l.num <= u.to }):
			return fmt.Sprintf("%s line %d holds more than one declaration", file, l.num)
		}
	}
	for _, u := range units {
		if why := p.declSide(file, group, u, text, changed, added); why != "" {
			return why
		}
	}
	return ""
}

// declSide counts a declaration the side changes, which it must change whole.
func (p *moveProof) declSide(file, group string, u unit, text []string, changed map[int]bool, added bool) string {
	if u.decl == nil || !slices.ContainsFunc(lineRange(u), func(n int) bool { return changed[n] }) {
		return ""
	}
	body := make([]string, 0, u.to-u.from+1)
	for _, n := range lineRange(u) {
		l := strings.TrimRight(lineAt(text, n), " \t\r")
		if strings.TrimSpace(l) != "" && !changed[n] {
			return fmt.Sprintf("%s changes part of %q", file, strings.TrimSpace(lineAt(text, u.start)))
		}
		body = append(body, l)
	}
	if fd, ok := u.decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "init" {
		return file + " moves func init, whose run order is behaviour"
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
func (p *moveProof) imports(file, group string, f *ast.File, changed func(token.Pos) bool, added bool) string {
	for _, spec := range f.Imports {
		ip := strings.Trim(spec.Path.Value, "`\"")
		name := importName(ip)
		if spec.Name != nil {
			name = spec.Name.Name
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
	return ""
}

// fileUnits are the package clause with its doc, and every top-level declaration with its doc.
func fileUnits(fset *token.FileSet, f *ast.File) []unit {
	lineOf := func(pos token.Pos) int { return fset.Position(pos).Line }
	pkg := unit{from: lineOf(f.Package), to: lineOf(f.Name.End())}
	if f.Doc != nil {
		pkg.from = lineOf(f.Doc.Pos())
	}
	units := []unit{pkg}
	for _, d := range f.Decls {
		u := unit{from: lineOf(d.Pos()), start: lineOf(d.Pos()), to: lineOf(d.End()), decl: d}
		if doc := declDoc(d); doc != nil {
			u.from = lineOf(doc.Pos())
		}
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			u.decl = nil
		}
		units = append(units, u)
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
