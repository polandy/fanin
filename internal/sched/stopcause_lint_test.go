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
		case *ast.FuncDecl:
			// The store's setters forward their own state argument.
			return !strings.HasPrefix(v.Name.Name, "SetTaskState")
		case *ast.CallExpr:
			if namesNoCause(v) {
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

// stateArgs is the position of the target state in each setter that names no cause by itself.
var stateArgs = map[string]int{"SetTaskState": 2, "SetTaskStateAt": 3, "SetTaskStateAttrs": 2}

// namesNoCause reports a move that may stop a task without a cause: into a literal stop state, or into a state
// only known at run time unless SetTaskStateAttrs gets attrs for it.
func namesNoCause(c *ast.CallExpr) bool {
	fun, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	at, ok := stateArgs[fun.Sel.Name]
	if !ok || len(c.Args) <= at {
		return false
	}
	to := c.Args[at]
	if isLiteralState(to) {
		return isStopState(to)
	}
	return fun.Sel.Name != "SetTaskStateAttrs" || typeName(c.Args[len(c.Args)-1]) == "nil"
}

func isLiteralState(e ast.Expr) bool {
	s, ok := e.(*ast.SelectorExpr)
	return ok && typeName(s.X) == "model" && strings.HasPrefix(s.Sel.Name, "Task")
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
	tx.SetTaskState(ctx, id, to, "d")
	tx.SetTaskStateAt(ctx, id, rev, task.State, "d")
	tx.SetTaskStateAttrs(ctx, id, to, "d", nil)
	tx.SetTaskStateAttrs(ctx, id, to, "d", attrs)
}
func (t *Tx) SetTaskState() { t.SetTaskStateAttrs(ctx, id, to, "d", nil) }`, 0)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"x.go:3: use SetTaskStateCause", "x.go:5: OwnerQuestion without Cause",
			"x.go:8: OwnerQuestion without Cause", "x.go:9: use SetTaskStateCause",
			"x.go:10: use SetTaskStateCause", "x.go:11: use SetTaskStateCause"}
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
