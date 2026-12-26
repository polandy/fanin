package main

import (
	"context"
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
)

// TestCLIOpensStoreReadOnly covers SCENARIOS SQ-6 and SQ-7.
func TestCLIOpensStoreReadOnly(t *testing.T) {
	t.Run("SQ-6_cli_leaves_an_older_schema_unmigrated", func(t *testing.T) {
		dir := doctorConfig(t)
		db, err := sql.Open("sqlite", filepath.Join(dir, "fanin.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		var latest int
		if err := db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&latest); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`DELETE FROM schema_migrations WHERE version = ?`, latest); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := runArgs(t, defaultRegistry, nil, flagConfig, dir, "worktrees")
		if code == cli.ExitOK || !strings.Contains(errOut, "start fanind once to migrate") {
			t.Errorf("worktrees = %d %q, want a schema mismatch error", code, errOut)
		}
		var got int
		if err := db.QueryRowContext(context.Background(), `SELECT MAX(version) FROM schema_migrations`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != latest-1 {
			t.Errorf("schema version = %d, want %d unchanged", got, latest-1)
		}
	})

	t.Run("SQ-7_every_store_open_passes_ReadOnly", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		doctorFiles, err := filepath.Glob("../../internal/doctor/*.go")
		if err != nil || len(doctorFiles) == 0 {
			t.Fatalf("doctor files = %v, %v; the check looks in the wrong place", doctorFiles, err)
		}
		calls := 0
		for _, f := range append(files, doctorFiles...) {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			tree, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(tree, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || !isSel(call.Fun, "store", "Open") {
					return true
				}
				calls++
				found := false
				for _, a := range call.Args {
					if c, ok := a.(*ast.CallExpr); ok && isSel(c.Fun, "store", "ReadOnly") {
						found = true
					}
				}
				if !found {
					t.Errorf("%s: store.Open without store.ReadOnly(); only fanind migrates", f)
				}
				return true
			})
		}
		if calls == 0 {
			t.Error("found no store.Open call; the check looks in the wrong place")
		}
	})
}

func isSel(e ast.Expr, pkg, name string) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := s.X.(*ast.Ident)
	return ok && id.Name == pkg && s.Sel.Name == name
}
