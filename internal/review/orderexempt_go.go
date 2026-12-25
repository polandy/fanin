package review

import (
	"context"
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
		name := importName(p)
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
