package review_test

import (
	"testing"
)

// edited is the diff of a file changed in place, with its hunks as git writes them.
func edited(file, hunks string) string {
	return "diff --git a/" + file + " b/" + file + "\nindex 1..2 100644\n--- a/" + file + "\n+++ b/" + file + "\n" +
		hunks
}

// randA is a declaration that uses the import m/rand.
const randA = "func A() int { return rand.N() }"

// moveCase is a PR diff with the Test-First: none trailer that fanind must refuse.
type moveCase struct {
	name, diff, want string
	files            []string
	before, blobs    []read
}

// moveA moves func A, three lines from line at of x.go, to the new file to.
func moveA(to string, at int) string {
	return edited(srcFile, "@@ -"+itoa(at)+",3 +"+itoa(at-1)+",0 @@\n-func A() int {\n-\treturn 1\n-}\n") +
		fileDiff(to, to, nil, []string{pkgLine, "", funcA, returnOne, "}"})
}

// TestOrderExemptMoveOC75 covers SCENARIOS OC-75: a pure move is proved only for whole func, method, type and const
// declarations moved byte for byte in one directory and package; everything else is refused.
func TestOrderExemptMoveOC75(t *testing.T) {
	noGo := ", and a pure move changes Go files only"
	notAdded := ", which is not added byte for byte in a file of the same build"
	xAt := func(x string) []read { return []read{blob(mergeBase, srcFile, x)} }
	for _, tt := range []moveCase{
		{name: "swapped_detached_go_embed_comments",
			diff: edited(srcFile, "@@ -3 +3 @@\n-//go:embed a.txt\n+//go:embed b.txt\n@@ -5 +5 @@\n-//go:embed b.txt\n"+
				"+//go:embed a.txt\n"),
			want:  `internal/x/x.go holds the directive "//go:embed a.txt"`,
			blobs: xAt("package x\n\n//go:embed a.txt\n\n//go:embed b.txt\n\nvar b string\n")},
		{name: "package_main_changed_to_package_t", diff: edited(srcFile, "@@ -1 +1 @@\n-package main\n+package t\n"),
			want: "internal/x/x.go changes its package clause", blobs: xAt("package main\n\nfunc A() {}\n")},
		{name: "a_whole-file_rename_with_a_blank_import_into_another_package",
			diff: pureRename(wFile, "internal/y/w.go"), want: wFile + " is renamed to internal/y/w.go, another directory"},
		{name: "a_whole-file_rename_with_a_method_into_another_package",
			diff: pureRename("internal/x/t.go", "internal/y/t.go"),
			want: "internal/x/t.go is renamed to internal/y/t.go, another directory"},
		{name: "a_rename_whose_old_path_git_quotes",
			diff: "diff --git \"a/internal/x/\\tw.go\" b/internal/x/v.go\nsimilarity index 100%\n" +
				"rename from \"internal/x/\\tw.go\"\nrename to internal/x/v.go\n",
			want: "a file with a path git quotes changes"},
		{name: "package_json_scripts", diff: fileDiff(pkgJSON, pkgJSON, []string{`"t": "a"`}, []string{`"t": "b"`}),
			want: pkgJSON + " changes" + noGo, files: []string{pkgJSON}, before: []read{}},
		{name: "run_steps_of_an_action",
			diff: fileDiff(".github/actions/a/action.yml", ".github/actions/a/action.yml", []string{"run: a"},
				[]string{"run: b"}),
			want: ".github/actions/a/action.yml changes" + noGo, files: []string{".github/actions/a/action.yml"},
			before: []read{{showArgv(moveSHA, ".github/actions/a/action.yml"), diffOf("+x")}}},
		{name: "a_line_directive", diff: edited(srcFile, "@@ -5 +5 @@\n-\tcheck()\n+\tdel()\n"),
			want:  `internal/x/x.go holds the directive "//line a.go:1"`,
			blobs: xAt("package x\n\n//line a.go:1\nfunc A() {\n\tcheck()\n}\n")},
		{name: "an_export_directive", diff: moveA(yFile, 4), want: `internal/x/x.go holds the directive "//export B"`,
			blobs: xAt("package x\n\n//export B\nfunc A() int {\n\treturn 1\n}\n")},
		{name: "a_plus_build_line", diff: moveA(yFile, 5), want: `internal/x/x.go holds the directive "// +build linux"`,
			blobs: xAt("// +build linux\n\npackage x\n\nfunc A() int {\n\treturn 1\n}\n")},
		{name: "a_cgo_preamble", diff: moveA(yFile, 6), want: `internal/x/x.go imports "C", whose preamble is code`,
			blobs: xAt("package x\n\n// #define N 1\nimport \"C\"\n\nfunc A() int {\n\treturn 1\n}\n")},
		{name: "a_file_with_func_init", diff: moveA(yFile, 5), want: "internal/x/x.go holds func init",
			blobs: xAt("package x\n\nfunc init() {}\n\nfunc A() int {\n\treturn 1\n}\n")},
		{name: "a_removed_package_var", diff: edited(srcFile, "@@ -3 +2,0 @@\n-var v = 1\n"),
			want:  `internal/x/x.go adds, removes, moves or changes the package var "var v = 1"`,
			blobs: xAt("package x\n\nvar v = 1\n")},
		{name: "an_added_package_var", diff: edited(srcFile, "@@ -2,0 +3 @@\n+var v = 1\n"),
			want:  `internal/x/x.go adds, removes, moves or changes the package var "var v = 1"`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n"), blob(headSHA, srcFile, "package x\n\nvar v = 1\n")}},
		{name: "a_renamed_file_with_a_package_var", diff: pureRename(wFile, "internal/x/v.go"),
			want: `internal/x/v.go is renamed and holds the package var "var v = 1"`,
			blobs: []read{blob(mergeBase, wFile, "package x\n\nvar v = 1\n"),
				blob(headSHA, "internal/x/v.go", "package x\n\nvar v = 1\n")}},
		{name: "a_renamed_file_with_a_blank_import", diff: pureRename(wFile, "internal/x/v.go"),
			want: `internal/x/v.go is renamed and holds the blank or dot import "embed"`,
			blobs: []read{blob(mergeBase, wFile, "package x\n"),
				blob(headSHA, "internal/x/v.go", "package x\n\nimport _ \"embed\"\n")}},
		{name: "an_added_blank_import", diff: edited(srcFile, "@@ -2,0 +3 @@\n+import _ \"embed\"\n"),
			want:  `internal/x/x.go adds, removes or moves the blank or dot import "embed"`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n"), blob(headSHA, srcFile, "package x\n\nimport _ \"embed\"\n")}},
		{name: "an_added_dot_import", diff: edited(srcFile, "@@ -2,0 +3 @@\n+import . \"strings\"\n"),
			want: `internal/x/x.go adds, removes or moves the blank or dot import "strings"`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n"),
				blob(headSHA, srcFile, "package x\n\nimport . \"strings\"\n")}},
		{name: "a_file_that_does_not_parse", diff: moveA(yFile, 3), want: "internal/x/x.go does not parse",
			blobs: xAt("package x\n\nfunc A() int {\n\treturn 1\n")},
		{name: "a_declaration_moved_to_another_directory", diff: moveA("internal/y/y.go", 3),
			want: "the move spans more than one directory: internal/x, internal/y"},
		{name: "a_changed_comment_outside_the_declarations", diff: edited(srcFile, "@@ -3 +3 @@\n-// a\n+// b\n"),
			want:  `internal/x/x.go changes the comment "// a" outside the declarations that move`,
			blobs: xAt("package x\n\n// a\n\nfunc A() {}\n")},
		{name: "an_edited_test_file", diff: edited(testFile, "@@ -3 +3 @@\n-\tA()\n+\tB()\n"),
			want: "test file " + testFile + " changes"},
		{name: "a_renamed_test_file", diff: pureRename(testFile, movedTest),
			want: "test file " + testFile + " -> " + movedTest + " changes"},
		{name: "a_rename_to_an_os_suffix", diff: pureRename(wFile, "internal/x/w_linux.go"),
			want: wFile + " is renamed to internal/x/w_linux.go, which changes its build"},
		{name: "a_rename_to_a_test", diff: pureRename(wFile, "internal/x/w_test.go"),
			want: "test file " + wFile + " -> internal/x/w_test.go changes"},
		{name: "a_mode_change", diff: "diff --git a/internal/x/w.go b/internal/x/w.go\nold mode 100644\nnew mode 100755\n",
			want: wFile + " changes its mode or is binary"},
		{name: "a_changed_line", diff: moveA(yFile, 5), want: xRemoves + `"func A() int {"` + notAdded,
			blobs: []read{blob(mergeBase, srcFile, lines(xBefore)), xAfterRead,
				blob(headSHA, yFile, "package x\n\nfunc A() int {\n\treturn 2\n}\n")}},
		{name: "a_blank_line_added_in_a_raw_string", diff: edited(srcFile, "@@ -3,0 +4 @@\n+\n"),
			want: "internal/x/x.go changes part of \"const s = `a\"",
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nconst s = `a\nb`\n"),
				blob(headSHA, srcFile, "package x\n\nconst s = `a\n\nb`\n")}},
		{name: "an_import_replaced_by_a_package_of_another_path",
			diff: edited(srcFile, "@@ -3 +3 @@\n-import \"crypto/rand\"\n+import \"example.com/m/weak\"\n"),
			want: `internal/x/x.go replaces the import "crypto/rand" by "example.com/m/weak"`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nimport \"crypto/rand\"\n"),
				blob(headSHA, srcFile, "package x\n\nimport \"example.com/m/weak\"\n")}},
		{name: "a_declaration_moved_into_a_file_with_an_import_the_source_lacks",
			diff: modified(srcFile, movedA) + edited(yFile, "@@ -4,0 +5,3 @@\n+func A() int {\n+\treturn 1\n+}\n"),
			want: `internal/x/y.go imports "os", which no file its code moves from imports`,
			blobs: []read{blob(mergeBase, srcFile, lines(xBefore)), xAfterRead,
				blob(mergeBase, yFile, "package x\n\nimport \"os\"\n\nfunc C() { _ = os.Args }\n"), blob(headSHA, yFile,
					"package x\n\nimport \"os\"\n\nfunc A() int {\n\treturn 1\n}\n\nfunc C() { _ = os.Args }\n")}},
		{name: "an_added_declaration", diff: moveA(yFile, 5) + edited(wFile, "@@ -2,0 +3 @@\n+func C() {}\n"),
			want: `internal/x/w.go adds "func C() {}", which was not removed byte for byte from a file of the same build`,
			blobs: []read{blob(mergeBase, srcFile, lines(xBefore)), xAfterRead, blob(headSHA, yFile, lines(yAfter)),
				blob(mergeBase, wFile, "package x\n"), blob(headSHA, wFile, "package x\n\nfunc C() {}\n")}},
		{name: "a_file_of_another_package_in_the_directory", diff: moveA(yFile, 5),
			want: "internal/x/y.go declares package y, not x",
			blobs: []read{blob(mergeBase, srcFile, lines(xBefore)), xAfterRead,
				blob(headSHA, yFile, "package y\n\nfunc A() int {\n\treturn 1\n}\n")}},
		{name: "a_rename_to_an_ignored_name", diff: pureRename(wFile, "internal/x/_w.go"),
			want: wFile + " is renamed to internal/x/_w.go, which changes its build"},
		{name: "declarations_of_two_files_moved_into_one",
			diff: fileDiff(srcFile, srcFile, []string{pkgLine, "", emptyA}, nil) +
				fileDiff(wFile, wFile, []string{pkgLine, "", "func B() {}"}, nil) +
				fileDiff(yFile, yFile, nil, []string{pkgLine, "", emptyA, "", "func B() {}"}),
			want: "internal/x moves declarations out of more than one file: internal/x/x.go, internal/x/w.go",
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nfunc A() {}\n"),
				blob(mergeBase, wFile, "package x\n\nfunc B() {}\n"),
				blob(headSHA, yFile, "package x\n\nfunc A() {}\n\nfunc B() {}\n")}},
		{name: "a_deleted_import_named_like_a_built-in", diff: edited(srcFile, "@@ -3 +2,0 @@\n-import \"m/error\"\n"),
			want:  `internal/x/x.go changes the import "m/error", whose name error is a Go built-in`,
			blobs: xAt("package x\n\nimport \"m/error\"\n\nfunc A(e E) { error.Error(e) }\n")},
		{name: "a_deleted_versioned_import_named_like_a_built-in", diff: edited(srcFile, "@@ -3 +2,0 @@\n-import \"m/len/v2\"\n"),
			want:  `internal/x/x.go changes the import "m/len/v2", whose name len is a Go built-in`,
			blobs: xAt("package x\n\nimport \"m/len/v2\"\n")},
		{name: "a_deleted_import_while_no_declaration_moves",
			diff: edited(srcFile, "@@ -3,2 +2,0 @@\n-import \"m/weak\"\n-\n"),
			want: "internal/x/x.go changes imports while no declaration moves",
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nimport \"m/weak\"\n\nfunc A() {}\n"),
				blob(headSHA, srcFile, "package x\n\nfunc A() {}\n")}},
		{name: "a_declaration_moved_without_the_import_it_uses",
			diff: edited(srcFile, "@@ -5 +4,0 @@\n-"+randA+"\n") + fileDiff(yFile, yFile, nil, []string{pkgLine, "", randA}),
			want: `internal/x/y.go lacks the import "m/rand" that "` + randA + `" uses`,
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nimport \"m/rand\"\n\n"+randA+"\n"),
				blob(headSHA, srcFile, "package x\n\nimport \"m/rand\"\n"),
				blob(headSHA, yFile, "package x\n\n"+randA+"\n")}},
		{name: "an_added_empty_go_file",
			diff: "diff --git a/internal/x/e.go b/internal/x/e.go\nnew file mode 100644\nindex 0000000..e69de29\n" +
				moveDiff(movedA, yAfter),
			want: "internal/x/e.go does not parse", blobs: []read{blob(headSHA, "internal/x/e.go", "")}},
		{name: "code_on_the_line_of_an_import",
			diff: edited(srcFile, "@@ -3 +3 @@\n-import \"fmt\"\n+import \"fmt\"; const c = 1\n"),
			want: "internal/x/x.go line 3 holds more than one declaration",
			blobs: []read{blob(mergeBase, srcFile, "package x\n\nimport \"fmt\"\n"),
				blob(headSHA, srcFile, "package x\n\nimport \"fmt\"; const c = 1\n")}},
	} {
		t.Run("OC-75_"+tt.name+"_is_no_pure_move", func(t *testing.T) {
			files, before := tt.files, tt.before
			if files == nil {
				files, before = []string{srcFile, yFile}, goReads(srcFile)
			}
			facts, err := exemptFacts(t, newForge(nil), files, before, trailerOf("Test-First: none (pure move)"),
				diffReads(tt.diff, tt.blobs...)...)
			wantBrokenFact(t, facts, err, "says pure move, but "+tt.want)
		})
	}
}
