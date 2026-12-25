package review

import (
	"fmt"
	"go/ast"
	"go/token"
	"path"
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

// importFailure names an import that does not move with its code: a kept file that replaces an import by another,
// declarations that come out of more than one file, or a file that gains or holds an import no file its code moves
// from imports.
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
