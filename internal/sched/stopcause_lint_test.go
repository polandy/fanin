package sched

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// causelessStops lists the stops in file that name no cause: a move into an owner wait through SetTaskState and an
// owner question built without its Cause.
func causelessStops(fset *token.FileSet, file *ast.File) []string {
	var out []string
	miss := func(n ast.Node, what string) {
		p := fset.Position(n.Pos())
		out = append(out, fmt.Sprintf("%s:%d: %s", p.Filename, p.Line, what))
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.CallExpr:
			fun, ok := v.Fun.(*ast.SelectorExpr)
			if ok && slices.Contains([]string{"SetTaskState", "SetTaskStateAt", "SetTaskStateAttrs"}, fun.Sel.Name) &&
				slices.ContainsFunc(v.Args, isStopState) {
				miss(v, "use SetTaskStateCause")
			}
		case *ast.CompositeLit:
			for _, l := range questionLits(v) {
				if len(l.Elts) > 0 && !hasKey(l, "Cause") {
					miss(l, "OwnerQuestion without Cause")
				}
			}
		}
		return true
	})
	return out
}

// questionLits are the owner questions l writes: l itself, or the elided elements of a slice of them.
func questionLits(l *ast.CompositeLit) []*ast.CompositeLit {
	if a, ok := l.Type.(*ast.ArrayType); ok && typeName(a.Elt) == "OwnerQuestion" {
		var out []*ast.CompositeLit
		for _, e := range l.Elts {
			if el, ok := e.(*ast.CompositeLit); ok && el.Type == nil {
				out = append(out, el)
			}
		}
		return out
	}
	if typeName(l.Type) == "OwnerQuestion" {
		return []*ast.CompositeLit{l}
	}
	return nil
}

func isStopState(e ast.Expr) bool {
	s, ok := e.(*ast.SelectorExpr)
	return ok && slices.Contains([]string{"TaskPaused", "TaskNeedsOwner", "TaskFailed"}, s.Sel.Name)
}

func typeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.Ident:
		return t.Name
	}
	return ""
}

func hasKey(l *ast.CompositeLit, key string) bool {
	return slices.ContainsFunc(l.Elts, func(e ast.Expr) bool {
		kv, ok := e.(*ast.KeyValueExpr)
		return ok && typeName(kv.Key) == key
	})
}

// TestEveryStopNamesACause covers SCENARIOS AU-1: no stop site is left without a cause.
func TestEveryStopNamesACause(t *testing.T) {
	t.Run("AU-1_the_check_finds_a_missed_site", func(t *testing.T) {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x.go", `package x
func f() {
	tx.SetTaskState(ctx, id, model.TaskPaused, "d")
	tx.SetTaskState(ctx, id, model.TaskQueued, "d")
	_ = model.OwnerQuestion{Kind: model.QuestionStuck}
	_ = model.OwnerQuestion{Kind: model.QuestionStuck, Cause: model.StopOther}
	_ = model.OwnerQuestion{}
	_ = []model.OwnerQuestion{{Kind: model.QuestionStuck}}
}`, 0)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"x.go:3: use SetTaskStateCause", "x.go:5: OwnerQuestion without Cause",
			"x.go:8: OwnerQuestion without Cause"}
		if diff := cmp.Diff(want, causelessStops(fset, f)); diff != "" {
			t.Errorf("missed stops (-want +got):\n%s", diff)
		}
	})

	t.Run("AU-1_no_site_of_the_daemon_misses_one", func(t *testing.T) {
		fset := token.NewFileSet()
		files := 0
		err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			files++
			for _, m := range causelessStops(fset, f) {
				t.Error(m)
			}
			return nil
		})
		if err != nil || files == 0 {
			t.Fatalf("read %d files under internal: %v", files, err)
		}
	})
}
