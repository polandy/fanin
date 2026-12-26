package sched

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// capturingRigs lists the func literals of file that build a harness or rig and take no *testing.T of their own.
func capturingRigs(fset *token.FileSet, file *ast.File) []string {
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.FuncLit)
		if ok && returnsRig(lit.Type) && !takesT(lit.Type) {
			pos := fset.Position(lit.Pos())
			out = append(out, pos.String())
		}
		return true
	})
	return out
}

func returnsRig(ft *ast.FuncType) bool {
	return ft.Results != nil && slices.ContainsFunc(ft.Results.List, func(f *ast.Field) bool {
		star, ok := f.Type.(*ast.StarExpr)
		if !ok {
			return false
		}
		id, ok := star.X.(*ast.Ident)
		return ok && (id.Name == "harness" || strings.HasSuffix(id.Name, "Rig"))
	})
}

func takesT(ft *ast.FuncType) bool {
	return slices.ContainsFunc(ft.Params.List, func(f *ast.Field) bool {
		star, ok := f.Type.(*ast.StarExpr)
		if !ok {
			return false
		}
		sel, ok := star.X.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "T"
	})
}

// A closure on the parent's t makes newHarness call parent.Parallel from a subtest, which then waits for the whole
// sequential phase and is listed as the hung test of a package timeout.
func TestRigClosuresTakeTheirOwnT(t *testing.T) {
	t.Run("GT-13_no_rig_closure_builds_on_a_captured_t", func(t *testing.T) {
		files, err := filepath.Glob("*_test.go")
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		for _, name := range files {
			file, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, at := range capturingRigs(fset, file) {
				t.Errorf("%s: this closure builds a harness on a captured t; take t *testing.T as a parameter", at)
			}
		}
	})
	t.Run("GT-13_a_planted_capture_is_found_and_an_own_t_is_not", func(t *testing.T) {
		src := "package p\n" +
			"var a = func() *mergeRig { return nil }\n" +
			"var b = func(n int) (*harness, error) { return nil, nil }\n" +
			"var c = func(t *testing.T) *mergeRig { return nil }\n" +
			"var d = func() *config { return nil }\n"
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "planted.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{"planted.go:2:9", "planted.go:3:9"}, capturingRigs(fset, file)); diff != "" {
			t.Errorf("findings (-want +got):\n%s", diff)
		}
	})
}
