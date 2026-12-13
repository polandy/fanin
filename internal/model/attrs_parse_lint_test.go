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

// TestNoVerdictDetailParsing: readers outside model take a gate verdict through GateVerdictOf, never
// ParseGateVerdict over a Detail (SCENARIOS EA-15).
func TestNoVerdictDetailParsing(t *testing.T) {
	t.Run("EA-15_readers_use_GateVerdictOf_not_ParseGateVerdict", func(t *testing.T) {
		for _, dir := range append(slices.Clone(detailLintDirs), "../notify", "../../cmd/fanin", "../../cmd/fanind") {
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
					if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "ParseGateVerdict" {
						t.Errorf("%s: ParseGateVerdict reads a detail; use model.GateVerdictOf", fset.Position(sel.Pos()))
					}
					return true
				})
			}
		}
	})
}
