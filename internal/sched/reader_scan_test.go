package sched

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
)

// optionalForgeIfaces maps each forge interface the gate may assert on its Reader to its type.
var optionalForgeIfaces = map[string]reflect.Type{
	"RunReader":     reflect.TypeOf((*forge.RunReader)(nil)).Elem(),
	"Patches":       reflect.TypeOf((*forge.Patches)(nil)).Elem(),
	"FileReader":    reflect.TypeOf((*forge.FileReader)(nil)).Elem(),
	"BaseSync":      reflect.TypeOf((*forge.BaseSync)(nil)).Elem(),
	"AddedFiles":    reflect.TypeOf((*forge.AddedFiles)(nil)).Elem(),
	"MergeBases":    reflect.TypeOf((*forge.MergeBases)(nil)).Elem(),
	"CompleteFiles": reflect.TypeOf((*forge.CompleteFiles)(nil)).Elem(),
}

// gateWrappers are the gate.Reader wrappers in this package.
var gateWrappers = map[string]reflect.Type{
	"ciTap":      reflect.TypeOf((*ciTap)(nil)),
	"headReader": reflect.TypeOf((*headReader)(nil)),
}

// parseDir parses the non-test Go files of dir.
func parseDir(t *testing.T, dir string) []*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("glob %s: %v (%d files)", dir, err, len(paths))
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		files = append(files, f)
	}
	return files
}

// TestGateReaderWrappersForwardEveryAssertedInterface covers MG-30: no wrapper may hide an interface the gate asserts.
func TestGateReaderWrappersForwardEveryAssertedInterface(t *testing.T) {
	asserted := map[string]bool{}
	{
		for _, f := range parseDir(t, "../gate") {
			ast.Inspect(f, func(n ast.Node) bool {
				ta, ok := n.(*ast.TypeAssertExpr)
				if !ok || ta.Type == nil {
					return true
				}
				if sel, ok := ta.Type.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "forge" {
						asserted[sel.Sel.Name] = true
					}
				}
				return true
			})
		}
	}
	if len(asserted) == 0 {
		t.Fatal("found no forge interface assertion in internal/gate; the scan is broken")
	}
	for name := range asserted {
		iface, known := optionalForgeIfaces[name]
		if !known {
			t.Errorf("the gate asserts forge.%s: add it to optionalForgeIfaces and forward it in every wrapper", name)
			continue
		}
		for wname, wt := range gateWrappers {
			if !wt.Implements(iface) {
				t.Errorf("%s hides forge.%s, which the gate asserts on its Reader: forward it", wname, name)
			}
		}
	}

	// Every struct embedding gate.Reader here must be in gateWrappers.
	{
		for _, f := range parseDir(t, ".") {
			for _, d := range f.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok {
					continue
				}
				for _, s := range gd.Specs {
					ts, ok := s.(*ast.TypeSpec)
					if !ok {
						continue
					}
					st, isStruct := ts.Type.(*ast.StructType)
					if !isStruct {
						continue
					}
					for _, fld := range st.Fields.List {
						sel, ok := fld.Type.(*ast.SelectorExpr)
						if !ok || len(fld.Names) != 0 || sel.Sel.Name != "Reader" {
							continue
						}
						if id, ok := sel.X.(*ast.Ident); ok && id.Name == "gate" {
							if _, listed := gateWrappers[ts.Name.Name]; !listed {
								t.Errorf("%s embeds gate.Reader: add it to gateWrappers", ts.Name.Name)
							}
						}
					}
				}
			}
		}
	}
}
