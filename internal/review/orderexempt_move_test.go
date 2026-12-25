package review_test

import (
	"strings"
	"testing"
)

// edited is the diff of a file changed in place, with its hunks as git writes them.
func edited(file, hunks string) string {
	return "diff --git a/" + file + " b/" + file + "\nindex 1..2 100644\n--- a/" + file + "\n+++ b/" + file + "\n" +
		hunks
}

// TestOrderExemptMoveUnitsOC75 covers SCENARIOS OC-75: a pure move moves whole Go declarations within one package
// and build, and outside Go only renames files; reordered statements, moved directives and changed imports fail.
func TestOrderExemptMoveUnitsOC75(t *testing.T) {
	pureMove := trailerOf("Test-First: none (pure move)")
	notUnchanged := ", which is not added unchanged in the same package and build"
	for _, tt := range []struct {
		name, diff, want string
		files            []string
		before           []read
		blobs            []read
	}{
		{
			name:  "a_statement_moved_above_a_check",
			diff:  edited(srcFile, "@@ -5 +4,0 @@\n-\tdel()\n@@ -3,0 +4 @@\n+\tdel()\n"),
			want:  `internal/x/x.go changes part of "func A() {"`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nfunc A() {\n\tcheck()\n\tdel()\n}\n")},
		},
		{
			name:   "an_exit_moved_above_a_check_in_a_script",
			diff:   edited("scripts/a.sh", "@@ -3 +2,0 @@\n-exit 0\n@@ -1,0 +2 @@\n+exit 0\n"),
			want:   "scripts/a.sh changes lines, and outside Go a pure move is a rename without a content change",
			files:  []string{"scripts/a.sh"},
			before: []read{{showArgv(moveSHA, "scripts/a.sh"), diffOf("+x")}},
		},
		{
			name:   "a_re-indented_yaml_line",
			diff:   edited("deploy/a.yml", "@@ -2 +2 @@\n-  a: 1\n+a: 1\n"),
			want:   "deploy/a.yml changes lines, and outside Go a pure move is a rename without a content change",
			files:  []string{"deploy/a.yml"},
			before: []read{{showArgv(moveSHA, "deploy/a.yml"), diffOf("+x")}},
		},
		{
			name: "a_build_line_moved_to_another_file",
			diff: edited(srcFile, "@@ -1,2 +0,0 @@\n-//go:build linux\n-\n") +
				fileDiff(yFile, yFile, nil, []string{"//go:build linux", "", pkgLine}),
			want:  `internal/x/x.go changes "//go:build linux" above its package clause, which sets its build and directives`,
			blobs: []read{blob(mergeBase, srcFile, "//go:build linux\n\npackage x\n\nfunc A() {}\n")},
		},
		{
			name:  "a_declaration_moved_to_another_package",
			diff:  modified(srcFile, movedA) + fileDiff("internal/y/y.go", "internal/y/y.go", nil, yInY),
			want:  `internal/x/x.go removes "func A() int {"` + notUnchanged,
			blobs: []read{blob(mergeBase, srcFile, lines(xBefore)), blob(headSHA, "internal/y/y.go", lines(yInY))},
		},
		{
			name:  "a_declaration_moved_to_a_file_of_another_build",
			diff:  modified(srcFile, movedA) + fileDiff("internal/x/y_linux.go", "internal/x/y_linux.go", nil, yAfter),
			want:  `internal/x/x.go removes "func A() int {"` + notUnchanged,
			blobs: []read{blob(mergeBase, srcFile, lines(xBefore)), blob(headSHA, "internal/x/y_linux.go", lines(yAfter))},
		},
		{
			name: "a_moved_init_function",
			diff: edited(srcFile, "@@ -3 +2,0 @@\n-func init() {}\n") + fileDiff(yFile, yFile, nil,
				[]string{pkgLine, "", "func init() {}"}),
			want:  `internal/x/x.go moves "func init() {}", whose initialisation order is behaviour`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nfunc init() {}\n")},
		},
		{
			name: "import_aliases_swapped_in_one_file",
			diff: edited(srcFile, "@@ -4,2 +4,2 @@\n-\ta \"example.com/p\"\n-\tb \"example.com/q\"\n"+
				"+\ta \"example.com/q\"\n+\tb \"example.com/p\"\n"),
			want: `internal/x/x.go imports "example.com/q" in place of "example.com/p"`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nimport (\n\ta \"example.com/p\"\n\tb \"example.com/q\"\n)\n"),
				blob(headSHA, srcFile, "package x\n\nimport (\n\ta \"example.com/q\"\n\tb \"example.com/p\"\n)\n")},
		},
		{
			name: "import_paths_swapped_between_two_files",
			diff: edited(srcFile, "@@ -3 +3 @@\n-import \"crypto/rand\"\n+import \"math/rand\"\n") +
				edited(yFile, "@@ -3 +3 @@\n-import \"math/rand\"\n+import \"crypto/rand\"\n"),
			want: `internal/x/x.go imports "math/rand" in place of "crypto/rand"`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nimport \"crypto/rand\"\n"),
				blob(headSHA, srcFile, "package x\n\nimport \"math/rand\"\n")},
		},
		{
			name: "code_on_the_line_of_an_import",
			diff: edited(srcFile, "@@ -3 +3 @@\n-import \"fmt\"\n+import \"fmt\"; var v = fmt.Sprint()\n"),
			want: "internal/x/x.go line 3 holds more than one declaration",
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nimport \"fmt\"\n"),
				blob(headSHA, srcFile, "package x\n\nimport \"fmt\"; var v = fmt.Sprint()\n")},
		},
	} {
		t.Run("OC-75_"+tt.name+"_is_no_pure_move", func(t *testing.T) {
			files, before := tt.files, tt.before
			if files == nil {
				files, before = []string{srcFile, yFile}, goReads(srcFile)
			}
			facts, err := exemptFacts(t, newForge(nil), files, before, pureMove,
				diffReads(tt.diff, tt.blobs...)...)
			wantBrokenFact(t, facts, err, "says pure move, but "+tt.want)
		})
	}
	for _, tt := range []struct{ name, from, to string }{
		{"a_workflow_out_of_its_directory", ".github/workflows/ci.yml", ".github/ci.yml"},
		{"a_renumbered_migration", "internal/store/migrations/0003_a.sql", "internal/store/migrations/0004_a.sql"},
		{"a_guard_file", ".golangci.yml", "config/.golangci.yml"},
	} {
		t.Run("OC-75_a_rename_of_"+tt.name+"_is_no_pure_move", func(t *testing.T) {
			diff := moveDiff(movedA, yAfter) + pureRename(tt.from, tt.to)
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
				diffReads(diff)...)
			wantBrokenFact(t, facts, err, "says pure move, but "+tt.from+" is renamed to "+tt.to+
				", which renames a workflow, a guard or a numbered file")
		})
	}
	t.Run("OC-74_a_declaration_reordered_in_its_file_is_a_pure_move", func(t *testing.T) {
		before := "// Package x is x.\npackage x\n\n// A is one.\nfunc A() int {\n\treturn 1\n}\n\nfunc B() {}\n"
		after := "// Package x is x.\npackage x\n\nfunc B() {}\n\n// A is one.\nfunc A() int {\n\treturn 1\n}\n"
		diff := edited(srcFile, "@@ -4,5 +3,0 @@\n-// A is one.\n-func A() int {\n-\treturn 1\n-}\n-\n"+
			"@@ -9,0 +5,5 @@\n+\n+// A is one.\n+func A() int {\n+\treturn 1\n+}\n")
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile}, goReads(srcFile), pureMove,
			diffReads(diff, blob(mergeBase, srcFile, before), blob(headSHA, srcFile, after))...)
		wantExempt(t, facts, err, "pure move")
	})
}

var yInY = []string{"package y", "", funcA, returnOne, "}"}

// TestOrderExemptGuardsOC75 covers SCENARIOS OC-75: guard files are no config, and an indented trailer is no trailer.
func TestOrderExemptGuardsOC75(t *testing.T) {
	for _, file := range []string{".golangci.yml", "quality/baseline.json", ".fanin/project.yml"} {
		t.Run("OC-75_the_guard_file_"+file+"_is_not_config_only", func(t *testing.T) {
			diff := fileDiff(file, file, []string{"a: 1"}, []string{"a: 2"})
			var before []read
			if !strings.HasSuffix(file, ".json") {
				before = []read{{showArgv(moveSHA, file), diffOf("+x")}}
			}
			facts, err := exemptFacts(t, newForge(nil), []string{file}, before,
				trailerOf("Test-First: none (config only)"), diffReads(diff)...)
			wantBrokenFact(t, facts, err, "says config only, but "+file+" is a guard file")
		})
	}
	t.Run("OC-75_an_indented_trailer_is_no_trailer", func(t *testing.T) {
		facts, err := exemptFacts(t, newForge(nil), []string{faninJSON}, nil,
			trailerOf("  Test-First: none (config only)"))
		wantBrokenFact(t, facts, err, "no commit changes test files")
		if len(facts) == 1 && containsAny(facts[0].Reason, "exempt", "Test-First") {
			t.Errorf("reason %q reads the indented trailer", facts[0].Reason)
		}
	})
}
