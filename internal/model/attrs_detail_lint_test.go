package model_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// detailLintTypes are the event types whose detail holds no value that is an attr (SCENARIOS EA-15).
var detailLintTypes = map[string]bool{"EventGateVerdict": true, "EventReviewResult": true, "EventRunState": true}

// detailLintDirs are the packages that write those events.
var detailLintDirs = []string{"../sched", "../store", "../api", "../verify", "../report"}

func exprText(fset *token.FileSet, e ast.Expr) string {
	var b bytes.Buffer
	_ = printer.Fprint(&b, fset, e)
	return b.String()
}

// unwrap strips string(x) and strconv.Itoa(x) conversions.
func unwrap(e ast.Expr) ast.Expr {
	for {
		call, ok := e.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return e
		}
		switch f := call.Fun.(type) {
		case *ast.Ident:
			if f.Name != "string" {
				return e
			}
		case *ast.SelectorExpr:
			if f.Sel.Name != "Itoa" {
				return e
			}
		default:
			return e
		}
		e = call.Args[0]
	}
}

// attrValueInDetail reports every model.Event literal of a covered type in file whose Detail expression holds an
// expression that is also a value of its Attrs literal.
func attrValueInDetail(fset *token.FileSet, file *ast.File) []string {
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		var typ, detail ast.Expr
		var attrs *ast.CompositeLit
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			switch exprText(fset, kv.Key) {
			case "Type":
				typ = kv.Value
			case "Detail":
				detail = kv.Value
			case "Attrs":
				attrs, _ = kv.Value.(*ast.CompositeLit)
			}
		}
		sel, ok := typ.(*ast.SelectorExpr)
		if !ok || !detailLintTypes[sel.Sel.Name] || detail == nil || attrs == nil {
			return true
		}
		values := map[string]bool{}
		for _, e := range attrs.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				values[exprText(fset, unwrap(kv.Value))] = true
			}
		}
		ast.Inspect(detail, func(m ast.Node) bool {
			if e, ok := m.(ast.Expr); ok && values[exprText(fset, unwrap(e))] {
				out = append(out, fset.Position(e.Pos()).String()+": "+exprText(fset, e))
			}
			return true
		})
		return true
	})
	return out
}

// TestNoAttrValueInDetail: a writer of gate_verdict, review_result or run_state never passes an attr value inside
// its detail (SCENARIOS EA-15).
func TestNoAttrValueInDetail(t *testing.T) {
	t.Run("EA-15_the_lint_finds_an_attr_value_in_a_detail", func(t *testing.T) {
		src := `package p
var _ = model.Event{Type: model.EventReviewResult, Detail: fmt.Sprintf("#%d head %s", pr, res.head),
	Attrs: model.Attrs{model.AttrHead: res.head}}
var _ = model.Event{Type: model.EventRunState, Detail: "x", Attrs: model.Attrs{model.AttrRunState: string(to)}}`
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "p.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := attrValueInDetail(fset, file)
		if len(got) != 1 || !strings.Contains(got[0], "res.head") {
			t.Errorf("findings = %v; want exactly res.head", got)
		}
	})

	t.Run("EA-15_no_writer_repeats_an_attr_in_its_detail", func(t *testing.T) {
		for _, dir := range detailLintDirs {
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
				for _, hit := range attrValueInDetail(fset, file) {
					t.Errorf("%s repeats an attr value in Detail; keep it in the attrs and render it with model.EventLine", hit)
				}
			}
		}
	})
}
