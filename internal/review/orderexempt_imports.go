package review

import (
	"fmt"
	"go/ast"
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
)

const ignoredBuild = "ignored"

// builtins are Go's predeclared identifiers: an import named like one changes what a selector on it means.
var builtins = []string{"any", "append", "bool", "byte", "cap", "clear", "close", "comparable", "complex",
	"complex64", "complex128", "copy", "delete", "error", "false", "float32", "float64", "imag", "int", "int8",
	"int16", "int32", "int64", "iota", "len", "make", "max", "min", "new", "nil", "panic", "print", "println", "real",
	"recover", "rune", "string", "true", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr"}

var (
	majorElem   = regexp.MustCompile(`^v[0-9]+$`)
	gopkgSuffix = regexp.MustCompile(`\.v[0-9]+$`)
)

// importNames are the names an import may bind: its alias, or for an unaliased path its last element and that
// element without a `/vN`, `.vN` or `go-` part, since the declared package name is not in the importing file.
func importNames(alias, ip string) []string {
	if alias != "" {
		return []string{alias}
	}
	elems := strings.Split(ip, "/")
	last := elems[len(elems)-1]
	name := last
	if len(elems) > 1 && majorElem.MatchString(name) {
		name = elems[len(elems)-2]
	}
	return slices.Compact([]string{last, strings.TrimPrefix(gopkgSuffix.ReplaceAllString(name, ""), "go-")})
}

// needs are the imports of pairs a declaration may use: those that may bind the base of a selector the file does not
// resolve itself.
func needs(d ast.Decl, pairs []string) []string {
	used := selectorBases(d)
	return slices.DeleteFunc(slices.Clone(pairs), func(pair string) bool {
		alias, q, _ := strings.Cut(pair, " ")
		ip := strings.Trim(q, `"`)
		return !slices.ContainsFunc(importNames(alias, ip), func(n string) bool { return slices.Contains(used, n) })
	})
}

// selectorBases are the names that are the base of a selector in root and that the file does not resolve itself.
func selectorBases(root ast.Node) []string {
	var used []string
	ast.Inspect(root, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Obj == nil {
				used = append(used, id.Name)
			}
		}
		return true
	})
	return used
}

// imports records a side's imports as alias and quoted path; a blank or dot import may not change, nor sit in a
// renamed file.
func (fs *fileSide) imports(f *ast.File, changed func(token.Pos) bool) string {
	for _, spec := range f.Imports {
		ip := strings.Trim(spec.Path.Value, "`\"")
		alias := ""
		if spec.Name != nil {
			alias = spec.Name.Name
		}
		pair := alias + " " + strconv.Quote(ip)
		fs.pairs = append(fs.pairs, pair)
		isChanged := changed(spec.Pos())
		if isChanged {
			fs.changed = append(fs.changed, pair)
		}
		if i := slices.IndexFunc(importNames(alias, ip), func(n string) bool { return slices.Contains(builtins, n) }); isChanged && i >= 0 {
			return fmt.Sprintf("%s changes the import %q, whose name %s is a Go built-in", fs.file, ip,
				importNames(alias, ip)[i])
		}
		switch {
		case alias != "_" && alias != ".":
		case fs.renamed:
			return fmt.Sprintf("%s is renamed and holds the blank or dot import %q", fs.file, ip)
		case isChanged:
			return fmt.Sprintf("%s adds, removes or moves the blank or dot import %q", fs.file, ip)
		}
	}
	return ""
}

// importFailure names an import that does not move with its code: a file that changes an import and holds a selector
// on a Go built-in, a kept file that replaces an import by another, declarations that come out of more than one file,
// or a file that gains or holds an import no file its code moves from imports.
func (p *moveProof) importFailure() string {
	if why := p.builtinFailure(); why != "" {
		return why
	}
	for _, h := range p.sides {
		if why := p.replaced(h); why != "" {
			return why
		}
	}
	if i := slices.IndexFunc(p.sides, func(s fileSide) bool { return len(s.changed) > 0 }); i >= 0 && len(p.uses) == 0 {
		return p.sides[i].file + " changes imports while no declaration moves"
	}
	if why := p.missingImport(); why != "" {
		return why
	}
	return p.sourceFailure()
}

// builtinFailure names a file that changes an import on one side and holds on either side a selector on a name of a Go
// built-in: the import's declared package name, which its path may not show, can be that name.
func (p *moveProof) builtinFailure() string {
	for _, c := range p.sides {
		if len(c.changed) == 0 {
			continue
		}
		for _, s := range p.sides {
			if s.id == c.id && s.builtin != "" {
				return fmt.Sprintf("%s changes an import and holds a selector on %s, a Go built-in that an imported "+
					"package may be named like", s.file, s.builtin)
			}
		}
	}
	return ""
}

// sourceFailure names declarations that come out of more than one file, or a file that gains or holds an import no
// file its code moves from imports.
func (p *moveProof) sourceFailure() string {
	for _, h := range p.sides {
		if !h.added || !h.units && len(h.changed) == 0 {
			continue
		}
		var from, allowed []string
		for _, b := range p.sides {
			if !b.added && b.units && b.build == h.build && !slices.Contains(from, b.file) {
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

// missingImport names a file that receives a declaration without an import the declaration may use in its source.
func (p *moveProof) missingImport() string {
	for _, a := range p.uses {
		for _, r := range p.uses {
			if !a.added || r.added || r.key != a.key {
				continue
			}
			if i := slices.IndexFunc(r.needs, func(n string) bool { return !slices.Contains(a.pairs, n) }); i >= 0 {
				return fmt.Sprintf("%s lacks the import %s that %q uses", a.file, importPath(r.needs[i]), a.first)
			}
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
