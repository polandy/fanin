package sched

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// guardedDirs are the packages whose decisions read state rows, never a task's event list.
var guardedDirs = []string{".", "../owner", "../arbiter"}

// eventsReaders are the files that still read Store.Events, each a follow-up to move onto facts; the list only
// shrinks (SCENARIOS OA-93).
var eventsReaders = []string{
	"activity.go", "auto_resume.go", "breaker.go", "clash.go", "clash_hold.go", "clash_wait.go", "continuation.go",
	"env_broken.go", "merge_conflict.go", "outage.go", "red_failures.go", "repeat_red.go", "scope_resume.go",
	"stall_resume.go", "sticky_red.go", "stored_result.go", "triage.go", "watch.go",
}

// eventsCalls lists the files of dir whose non-test source calls a two-argument Events method, as dir/file.
func eventsCalls(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if callsEvents(t, f, src) {
			out = append(out, f)
		}
	}
	return out
}

// callsEvents reports whether src calls an Events method with a context and a task, the Store.Events shape.
func callsEvents(t *testing.T, name string, src []byte) bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Events" {
			found = true
		}
		return true
	})
	return found
}

func TestNoEventReadsInDecisions(t *testing.T) {
	t.Run("OA-93_no_decision_file_outside_the_shrinking_list_reads_Store_Events", func(t *testing.T) {
		var got []string
		for _, dir := range guardedDirs {
			for _, f := range eventsCalls(t, dir) {
				if dir == "." {
					got = append(got, filepath.Base(f))
				} else {
					t.Errorf("%s calls Store.Events: decide on the task_loop or runs facts, see docs/dev/spec/store.md", f)
				}
			}
		}
		for _, f := range got {
			if !slices.Contains(eventsReaders, f) {
				t.Errorf("%s calls Store.Events: decide on the task_loop or runs facts, see docs/dev/spec/store.md", f)
			}
		}
		for _, f := range eventsReaders {
			if !slices.Contains(got, f) {
				t.Errorf("%s no longer calls Store.Events: remove it from eventsReaders", f)
			}
		}
	})
	t.Run("OA-94_a_planted_Events_call_is_found_and_a_lookalike_is_not", func(t *testing.T) {
		planted := "package p\nfunc f() { evs, _ := s.d.Store.Events(ctx, id); _ = evs }\n"
		if !callsEvents(t, "planted.go", []byte(planted)) {
			t.Error("a planted Store.Events call was not found")
		}
		for _, src := range []string{
			"package p\nfunc f() { s.Events(ctx) }\n",
			"package p\nfunc f() { s.EventsAfter(ctx, 1) }\n",
			"package p\nfunc f() { _ = model.EventTaskState }\n",
		} {
			if callsEvents(t, "clean.go", []byte(src)) {
				t.Errorf("%q was flagged, want clean", src)
			}
		}
	})
}
