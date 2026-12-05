package model_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The packages whose events carry attrs, and the strings functions that take a value apart.
var (
	lintDirs     = []string{"../notify", "../sched"}
	parsingFuncs = []string{"Cut", "CutPrefix", "CutSuffix", "Split", "SplitN", "SplitAfter", "SplitAfterN",
		"Fields", "FieldsFunc"}
	scanFuncs = []string{"Sscanf", "Sscan", "Sscanln"}
)

// legacyFunc reports whether the function name may parse a Detail: only the legacy fallbacks do.
func legacyFunc(name string) bool { return strings.HasPrefix(name, "legacy") }

// overDetail reports whether any argument of call is a selector named Detail.
func overDetail(call *ast.CallExpr) bool {
	for _, arg := range call.Args {
		if sel, ok := arg.(*ast.SelectorExpr); ok && sel.Sel.Name == "Detail" {
			return true
		}
	}
	return false
}

// TestNoDetailParsingOutsideLegacy: strings.Cut, Split, Fields and Sscanf over a field named Detail appear in
// internal/notify and internal/sched only inside legacy* functions, and attrs are never built from a literal key
// (SCENARIOS EA-12).
func TestNoDetailParsingOutsideLegacy(t *testing.T) {
	t.Run("EA-12_no_detail_parsing_outside_legacy_functions", func(t *testing.T) {
		for _, dir := range lintDirs {
			files, err := filepath.Glob(filepath.Join(dir, "*.go"))
			if err != nil || len(files) == 0 {
				t.Fatalf("glob %s = %v, %v; want files", dir, files, err)
			}
			fset := token.NewFileSet()
			for _, f := range files {
				if strings.HasSuffix(f, "_test.go") {
					continue
				}
				file, err := parser.ParseFile(fset, f, nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				for _, decl := range file.Decls {
					fn, ok := decl.(*ast.FuncDecl)
					if !ok || fn.Body == nil || legacyFunc(fn.Name.Name) {
						continue
					}
					ast.Inspect(fn.Body, func(n ast.Node) bool {
						call, ok := n.(*ast.CallExpr)
						if !ok || !overDetail(call) {
							return true
						}
						sel, ok := call.Fun.(*ast.SelectorExpr)
						if !ok {
							return true
						}
						if pkg, ok := sel.X.(*ast.Ident); ok && (pkg.Name == "strings" && slices.Contains(parsingFuncs, sel.Sel.Name) ||
							pkg.Name == "fmt" && slices.Contains(scanFuncs, sel.Sel.Name)) {
							t.Errorf("%s: %s.%s over Detail in %s; read the typed attrs and keep the parse in a legacy* function",
								fset.Position(call.Pos()), pkg.Name, sel.Sel.Name, fn.Name.Name)
						}
						return true
					})
				}
			}
		}
	})

	t.Run("EA-12_attrs_keys_are_model_constants", func(t *testing.T) {
		for _, dir := range append(lintDirs, "../store", "../report", "../verify") {
			files, err := filepath.Glob(filepath.Join(dir, "*.go"))
			if err != nil {
				t.Fatal(err)
			}
			fset := token.NewFileSet()
			for _, f := range files {
				if strings.HasSuffix(f, "_test.go") {
					continue
				}
				file, err := parser.ParseFile(fset, f, nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				ast.Inspect(file, func(n ast.Node) bool {
					lit, ok := n.(*ast.CompositeLit)
					if !ok {
						return true
					}
					sel, ok := lit.Type.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Attrs" {
						return true
					}
					for _, e := range lit.Elts {
						if kv, ok := e.(*ast.KeyValueExpr); ok {
							if _, isLit := kv.Key.(*ast.BasicLit); isLit {
								t.Errorf("%s: attrs key is a string literal; use a model.Attr constant", fset.Position(kv.Pos()))
							}
						}
					}
					return true
				})
			}
		}
	})
}
