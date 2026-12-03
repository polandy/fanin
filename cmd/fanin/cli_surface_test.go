package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	surfaceGolden = "cli-surface.golden"
	varSuffix     = "Var"
	flagKindVar   = "Var"
	// testOnlyCommand is registered from a _test file and is no part of the CLI.
	testOnlyCommand = "registrytest"
	// literalFlag marks a flag a command parses by hand, kept as a string constant such as "--json".
	literalFlag = "--"
)

// flagMethods are the FlagSet methods that define a flag, with the number of arguments of the call.
var flagMethods = map[string]int{
	"String": 3, "Int": 3, "Int64": 3, "Uint": 3, "Float64": 3, "Bool": 3, "Duration": 3,
	"StringVar": 4, "IntVar": 4, "Int64Var": 4, "UintVar": 4, "Float64Var": 4, "BoolVar": 4, "DurationVar": 4,
	"Var": 3,
}

// surface lists the registered commands and every flag the cmd/fanin sources define, one line each.
func surface(t *testing.T) string {
	t.Helper()
	lines := []string{"# fanin CLI surface; go test ./cmd/fanin -update rewrites it for a deliberate change", "", "commands:"}
	for _, c := range defaultRegistry.Commands() {
		if c.Name == testOnlyCommand {
			continue
		}
		lines = append(lines, "  "+c.Name)
	}
	lines = append(lines, "", "flags (file function: --name kind):")
	var flags []string
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("list the CLI sources: %v", err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, d := range f.Decls {
			flags = append(flags, declFlags(file, d)...)
		}
	}
	slices.Sort(flags)
	return strings.Join(append(lines, flags...), "\n") + "\n"
}

// declFlags returns the flags one declaration defines: FlagSet calls and string constants that are a "--name".
func declFlags(file string, d ast.Decl) []string {
	owner := "decl"
	if fd, ok := d.(*ast.FuncDecl); ok {
		owner = fd.Name.Name
	}
	var out []string
	ast.Inspect(d, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if v, err := strconv.Unquote(lit.Value); err == nil && len(v) > len(literalFlag) && strings.HasPrefix(v, literalFlag) &&
				!strings.ContainsAny(v, " =") {
				out = append(out, file+" "+owner+": "+v+" literal")
			}
			return true
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		argc, ok := flagMethods[sel.Sel.Name]
		if !ok || len(call.Args) != argc {
			return true
		}
		idx := 0
		if strings.HasSuffix(sel.Sel.Name, varSuffix) {
			idx = 1
		}
		lit, ok := call.Args[idx].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		name, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		kind := strings.TrimSuffix(sel.Sel.Name, varSuffix)
		if sel.Sel.Name == flagKindVar {
			kind = "value"
		}
		out = append(out, file+" "+owner+": --"+name+" "+strings.ToLower(kind))
		return true
	})
	return out
}

// see SCENARIOS AC-2: a removed or renamed command or flag changes the golden file.
func TestCLISurfaceGolden(t *testing.T) {
	got := surface(t)
	path := filepath.Join("testdata", surfaceGolden)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run go test ./cmd/fanin -update): %v", err)
	}
	if d := cmp.Diff(string(want), got); d != "" {
		t.Errorf("the CLI surface changed (-golden +now); a deliberate change is a breaking one for scripts, "+
			"run go test ./cmd/fanin -update and say so in the PR:\n%s", d)
	}
}

// see SCENARIOS AC-2: the scan finds the flags it is meant to guard, so an empty list cannot pass as a match.
func TestCLISurfaceFindsFlags(t *testing.T) {
	got := surface(t)
	for _, want := range []string{"  task\n", "main.go run: --config string", "cmd_task.go taskFlags: --project string"} {
		if !strings.Contains(got, want) {
			t.Errorf("surface lacks %q; the scan must see the commands and flags:\n%s", want, got)
		}
	}
}
