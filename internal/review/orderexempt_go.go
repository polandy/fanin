package review

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"strings"
)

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
