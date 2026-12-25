package review_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	moveSHA      = "1111111111111111"
	mergeBase    = "feedfacefeedface"
	yFile        = "internal/x/y.go"
	wFile        = "internal/x/w.go"
	zFile        = "internal/x/z.go"
	movedTest    = "internal/x/y_test.go"
	reasonMove   = "pure move"
	reasonConfig = "config only"
	faninJSON    = "deploy/fanin.json"
	returnOne    = "\treturn 1"
	funcA        = "func A() int {"
	pkgLine      = "package x"
	funcB        = "func B() { fmt.Println() }"
	emptyA       = "func A() {}"
	xRemoves     = "internal/x/x.go removes "
)

var (
	trailerArgv   = git("log", "--reverse", "--first-parent", "--no-merges", "--format=\x1e%H%n%B", "origin/main.."+headSHA)
	mergeBaseArgv = git("merge-base", "origin/main", headSHA)
	prDiffArgv    = git("diff", "--no-color", "--no-ext-diff", "--no-textconv", "--find-renames", "--unified=0",
		mergeBase, headSHA)
)

// git is the argv of a git query in the fixture repo.
func git(args ...string) []string { return append([]string{gitBin, "-C", repoDir}, args...) }

func blobArgv(rev, file string) []string { return git("cat-file", "blob", rev+":"+file) }

// trailerOf is the trailer log of one commit whose message carries the lines.
func trailerOf(lines ...string) testutil.Reply {
	return testutil.Reply{Stdout: "\x1e" + moveSHA + "\nrefactor: move\n\n" + strings.Join(lines, "\n") + "\n"}
}

// fileDiff is one file of a -U0 diff: a header line block, then one hunk per old and new side.
func fileDiff(oldPath, newPath string, removed, added []string) string {
	var b strings.Builder
	b.WriteString("diff --git a/" + oldPath + " b/" + newPath + "\n")
	from, to := "a/"+oldPath, "b/"+newPath
	switch {
	case len(removed) == 0:
		b.WriteString("new file mode 100644\n")
		from = "/dev/null"
	case len(added) == 0:
		b.WriteString("deleted file mode 100644\n")
		to = "/dev/null"
	}
	b.WriteString("index 1..2\n--- " + from + "\n+++ " + to + "\n")
	if len(removed) > 0 {
		b.WriteString("@@ -1," + itoa(len(removed)) + " +0,0 @@\n")
		for _, l := range removed {
			b.WriteString("-" + l + "\n")
		}
	}
	if len(added) > 0 {
		b.WriteString("@@ -0,0 +1," + itoa(len(added)) + " @@\n")
		for _, l := range added {
			b.WriteString("+" + l + "\n")
		}
	}
	return b.String()
}

func itoa(n int) string { return strconv.Itoa(n) }

func pureRename(from, to string) string {
	return "diff --git a/" + from + " b/" + to + "\nsimilarity index 100%\nrename from " + from + "\nrename to " + to + "\n"
}

// read is one git query and its answer.
type read struct {
	argv  []string
	reply testutil.Reply
}

// exemptFacts runs Facts on a one-commit PR of files whose order is broken, with the trailer log and the reads after it.
func exemptFacts(t *testing.T, f *fakeForge, files []string, before []read, trailer testutil.Reply,
	after ...read) ([]model.Fact, error) {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(fetchArgv, testutil.Reply{})
	rr.Expect(logArgv, logOf(files))
	for _, q := range before {
		rr.Expect(q.argv, q.reply)
	}
	rr.Expect(trailerArgv, trailer)
	for _, q := range after {
		rr.Expect(q.argv, q.reply)
	}
	_, facts, err := newSetup(rr, f).reviewer().Facts(context.Background(), request())
	rr.Done()
	return facts, err
}

// goReads are the order's reads of a commit changing Go files of internal/x: the helper check and the first diff.
func goReads(file string) []read {
	return []read{{packagesArgv(moveSHA, "internal/x/"), pkgX}, {showArgv(moveSHA, file), diffOf("-func A() {}")}}
}

func diffReads(diff string, blobs ...read) []read {
	return append([]read{{mergeBaseArgv, testutil.Reply{Stdout: mergeBase + "\n"}},
		{prDiffArgv, testutil.Reply{Stdout: diff}}}, blobs...)
}

func blob(rev, file, content string) read {
	return read{blobArgv(rev, file), testutil.Reply{Stdout: content}}
}

var (
	xBefore = []string{pkgLine, "", `import "fmt"`, "", funcA, returnOne, "}", "",
		funcB}
	yAfter = []string{pkgLine, "", funcA, returnOne, "}"}
)

func lines(ls []string) string { return strings.Join(ls, "\n") + "\n" }

// moveDiff moves func A from x.go to y.go, with y.go's added lines.
func moveDiff(removed, added []string) string {
	return modified(srcFile, removed) + fileDiff(yFile, yFile, nil, added)
}

// modified is a diff of a file that only loses lines.
func modified(file string, removed []string) string {
	var b strings.Builder
	b.WriteString("diff --git a/" + file + " b/" + file + "\nindex 1..2 100644\n--- a/" + file + "\n+++ b/" + file +
		"\n@@ -5," + itoa(len(removed)) + " +4,0 @@\n")
	for _, l := range removed {
		b.WriteString("-" + l + "\n")
	}
	return b.String()
}

var movedA = []string{funcA, returnOne, "}", ""}

// TestOrderExemptOC74 covers SCENARIOS OC-74: a proved Test-First trailer makes the order exempt.
func TestOrderExemptOC74(t *testing.T) {
	t.Run("OC-74_a_moved_function_with_unchanged_tests_and_the_trailer_is_exempt", func(t *testing.T) {
		diff := moveDiff(movedA, yAfter) + pureRename(testFile, movedTest)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile, movedTest}, goReads(srcFile),
			trailerOf("Test-First: none (pure move)"),
			diffReads(diff, blob(mergeBase, srcFile, lines(xBefore)), blob(headSHA, yFile, lines(yAfter)),
				blob(headSHA, movedTest, pkgLine+"\n"))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_a_config-only_PR_with_the_trailer_is_exempt", func(t *testing.T) {
		files := []string{faninJSON, "deploy/quill.ini", specFile}
		diff := fileDiff(files[0], files[0], []string{`"a": 1`}, []string{`"a": 2`}) +
			fileDiff(files[1], files[1], nil, []string{"[quill]"}) + fileDiff(specFile, specFile, nil, []string{"x"})
		facts, err := exemptFacts(t, newForge(nil), files, nil, trailerOf("Test-First: none (config only)"),
			diffReads(diff)...)
		wantExempt(t, facts, err, "config only")
	})
	t.Run("OC-74_a_file_split_in_two_is_a_pure_move", func(t *testing.T) {
		zAfter := []string{pkgLine, "", "import (", "\t\"fmt\"", ")", "", funcB}
		diff := fileDiff(srcFile, srcFile, xBefore, nil) + fileDiff(yFile, yFile, nil, yAfter) +
			fileDiff(zFile, zFile, nil, zAfter)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile, zFile}, goReads(srcFile),
			trailerOf("Test-First: none (pure move)"),
			diffReads(diff, blob(mergeBase, srcFile, lines(xBefore)), blob(headSHA, yFile, lines(yAfter)),
				blob(headSHA, zFile, lines(zAfter)))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_the_prompt_states_exempt_as_a_fact", func(t *testing.T) {
		files := []string{faninJSON}
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, logOf(files))
		rr.Expect(trailerArgv, trailerOf("Test-First: none (config only)"))
		for _, q := range diffReads(fileDiff(files[0], files[0], nil, []string{"{}"})) {
			rr.Expect(q.argv, q.reply)
		}
		rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
		rr.Expect(removeArgv, testutil.Reply{})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		p := promptOf(t, rr, 0)
		for _, want := range []string{"Test-first order: exempt", "config only", "do not report the order"} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt lacks %q", want)
			}
		}
		if strings.Contains(p, isBroken) {
			t.Errorf("prompt calls an exempt order broken")
		}
	})
}

func wantExempt(t *testing.T, facts []model.Fact, err error, reason string) {
	t.Helper()
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if len(facts) != 1 || !facts[0].Pass || !strings.Contains(facts[0].Reason, "exempt by the Test-First: none ("+
		reason+") trailer of "+moveSHA[:12]) {
		t.Errorf("facts = %+v, want a passing fact exempt by %q", facts, reason)
	}
}

func wantBrokenFact(t *testing.T, facts []model.Fact, err error, reason string) {
	t.Helper()
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if len(facts) != 1 || facts[0].Pass || !strings.Contains(facts[0].Reason, reason) {
		t.Errorf("facts = %+v, want a broken fact with %q", facts, reason)
	}
}

// TestOrderExemptBrokenOC75 covers SCENARIOS OC-75: a trailer fanind cannot prove leaves the order broken.
func TestOrderExemptBrokenOC75(t *testing.T) {
	pureMove := trailerOf("Test-First: none (pure move)")
	xBlob := blob(mergeBase, srcFile, lines(xBefore))
	for _, tt := range []struct {
		name    string
		removed []string
		added   []string
		want    string
	}{
		{"adds", movedA, append(slicesClone(yAfter), "", "func C() {}"),
			`internal/x/y.go adds "func C() {}", which was not removed unchanged in the same package and build`},
		{"drops", append(slicesClone(movedA), "func C() {}"), yAfter,
			xRemoves},
		{"changes", movedA, []string{pkgLine, funcA, "\treturn 2", "}"},
			xRemoves},
		{"renames_an_identifier", movedA, []string{pkgLine, "func AA() int {", returnOne, "}"},
			xRemoves},
	} {
		t.Run("OC-75_a_pure_move_that_"+tt.name+"_one_line_is_broken_and_names_the_file", func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
				diffReads(moveDiff(tt.removed, tt.added), xBlob, blob(headSHA, yFile, lines(tt.added)))...)
			wantBrokenFact(t, facts, err, "the trailer of "+moveSHA[:12]+" says pure move, but "+tt.want)
		})
	}
	t.Run("OC-75_an_edited_test_file_is_no_pure_move", func(t *testing.T) {
		diff := moveDiff(movedA, yAfter) + fileDiff(testFile, testFile, []string{"\tA()"}, []string{"\tB()"})
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile, testFile}, goReads(srcFile), pureMove,
			diffReads(diff)...)
		wantBrokenFact(t, facts, err, "says pure move, but test file internal/x/x_test.go changes")
	})
	t.Run("OC-75_a_mode_change_is_no_pure_move", func(t *testing.T) {
		diff := "diff --git a/scripts/a.sh b/scripts/a.sh\nold mode 100644\nnew mode 100755\n"
		facts, err := exemptFacts(t, newForge(nil), []string{"scripts/a.sh"},
			[]read{{showArgv(moveSHA, "scripts/a.sh"), diffOf("+x")}}, pureMove, diffReads(diff)...)
		wantBrokenFact(t, facts, err, "says pure move, but scripts/a.sh changes")
	})
	quoted := "diff --git \"a/internal/x/\\tx.go\" \"b/internal/x/\\tx.go\"\nindex 1..2 100644\n" +
		"--- \"a/internal/x/\\tx.go\"\n+++ \"b/internal/x/\\tx.go\"\n@@ -1 +1 @@\n-a\n+b\n"
	for _, tt := range []struct{ name, reason string }{{"pure_move", reasonMove}, {"config_only", reasonConfig}} {
		t.Run("OC-75_a_quoted_path_is_no_"+tt.name, func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{faninJSON}, nil,
				trailerOf("Test-First: none ("+tt.reason+")"), diffReads(quoted)...)
			wantBrokenFact(t, facts, err, "says "+tt.reason+", but a file with a quoted path changes")
		})
	}
	t.Run("OC-75_a_go_file_that_does_not_parse_is_no_pure_move", func(t *testing.T) {
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(moveDiff(movedA, yAfter), xBlob, blob(headSHA, yFile, "package x\nimport (\n"))...)
		wantBrokenFact(t, facts, err, "internal/x/y.go does not parse")
	})
	t.Run("OC-75_a_config_only_PR_with_a_test_file_is_not_exempt", func(t *testing.T) {
		diff := fileDiff(faninJSON, faninJSON, nil, []string{"{}"}) +
			fileDiff(testFile, testFile, nil, []string{pkgLine})
		facts, err := exemptFacts(t, newForge(nil), []string{faninJSON}, nil,
			trailerOf("Test-First: none (config only)"), diffReads(diff)...)
		wantBrokenFact(t, facts, err, "says config only, but test file internal/x/x_test.go changes")
	})
	goFile := "internal/config/defaults.go"
	for _, tt := range []struct {
		name, file, want string
		before           []read
	}{
		{"a_schema_file", "internal/config/config.schema.json", "is a schema", nil},
		{"a_workflow_file", ".github/workflows/ci.json", "is a workflow", nil},
		{"a_go_file", goFile, "is no config file", []read{{packagesArgv(moveSHA, "internal/config/"), pkgX},
			{showArgv(moveSHA, goFile), diffOf("+var a = 2")}}},
	} {
		t.Run("OC-75_"+tt.name+"_is_not_exempt", func(t *testing.T) {
			diff := fileDiff(tt.file, tt.file, []string{`"a": 1`}, []string{`"a": 2`})
			facts, err := exemptFacts(t, newForge(nil), []string{tt.file}, tt.before,
				trailerOf("Test-First: none (config only)"), diffReads(diff)...)
			wantBrokenFact(t, facts, err, "says config only, but "+tt.file+" "+tt.want)
		})
	}
	notAccepted := func(text string) string {
		return `reason "` + text + `" is not accepted; use pure move or config only, or commit the failing test first`
	}
	notForm := func(rest string) string {
		return `the trailer "Test-First: ` + rest + `" is not accepted; write Test-First: none (pure move) or ` +
			"Test-First: none (config only), or commit the failing test first"
	}
	for _, tt := range []struct{ name, line, want string }{
		{"pure_refactor", "Test-First: none (pure refactor)", notAccepted("pure refactor")},
		{"an_empty_reason", "Test-First: none ()", notAccepted("")},
		{"no_reason", "Test-First: none", notForm("none")},
		{"a_reason_without_none_and_parentheses", "Test-First: pure move", notForm("pure move")},
		{"a_reason_without_parentheses", "Test-First: none pure move", notForm("none pure move")},
		{"an_upper_case_reason", "Test-First: none (Pure Move)", notAccepted("Pure Move")},
	} {
		t.Run("OC-75_"+tt.name+"_is_broken", func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{faninJSON}, nil, trailerOf(tt.line))
			wantBrokenFact(t, facts, err, tt.want)
		})
	}
	t.Run("OC-75_a_trailer_in_the_PR_body_only_is_broken", func(t *testing.T) {
		f := newForge(nil)
		f.pr.Body = "Test-First: none (config only)"
		facts, err := exemptFacts(t, f, []string{faninJSON}, nil, trailerOf("no trailer here"))
		wantBrokenFact(t, facts, err, "no commit changes test files")
		if strings.Contains(facts[0].Reason, "exempt") {
			t.Errorf("reason %q claims an exemption", facts[0].Reason)
		}
	})
	mb := read{mergeBaseArgv, testutil.Reply{Stdout: mergeBase + "\n"}}
	for _, tt := range []struct {
		name    string
		trailer testutil.Reply
		after   []read
	}{
		{"the_trailer_log", gitFailure, nil},
		{"the_merge_base", pureMove, []read{{mergeBaseArgv, gitFailure}}},
		{"the_diff", pureMove, []read{mb, {prDiffArgv, gitFailure}}},
		{"a_file_before_the_move", pureMove,
			diffReads(moveDiff(movedA, yAfter), read{blobArgv(mergeBase, srcFile), gitFailure})},
		{"a_file_after_the_move", pureMove,
			diffReads(moveDiff(movedA, yAfter), xBlob, read{blobArgv(headSHA, yFile), gitFailure})},
	} {
		t.Run("OC-75_a_failing_git_read_of_"+tt.name+"_is_an_error", func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), tt.trailer,
				tt.after...)
			if err == nil || facts != nil {
				t.Errorf("Facts = %+v, %v, want an error and no fact", facts, err)
			}
		})
	}
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

func containsAny(s string, subs ...string) bool {
	return slices.ContainsFunc(subs, func(sub string) bool { return strings.Contains(s, sub) })
}

// TestOrderExemptRenameOC75 covers SCENARIOS OC-75: a rename into another kind or extension is no pure move.
func TestOrderExemptRenameOC75(t *testing.T) {
	for _, tt := range []struct{ name, from, to string }{
		{"source_to_non_source", wFile, "internal/x/w.go.txt"},
		{"source_to_docs", wFile, "docs/w.go"},
		{"source_to_test", wFile, "internal/x/w_test.go"},
		{"source_to_testdata", wFile, "internal/x/testdata/w.go"},
		{"source_to_another_extension", wFile, "internal/x/w.go.bak"},
		{"test_to_non_test", testFile, "internal/x/x_test.go.txt"},
		{"non_source_to_source", "internal/x/w.go.txt", wFile},
		{"test_into_testdata", testFile, "internal/x/testdata/x_test.go"},
		{"test_to_an_underscore_name", testFile, "internal/x/_x_test.go"},
		{"test_to_an_os_suffix", testFile, "internal/x/x_linux_test.go"},
		{"source_to_an_underscore_name", wFile, "internal/x/_w.go"},
		{"source_into_a_dot_directory", wFile, "internal/x/.old/w.go"},
		{"source_to_an_os_suffix", wFile, "internal/x/w_plan9.go"},
		{"source_to_an_arch_suffix", wFile, "internal/x/w_arm64.go"},
		{"source_to_another_os", "internal/x/w_linux.go", "internal/x/w_darwin.go"},
		{"source_to_an_os_suffix_before_a_dot", wFile, "internal/x/w_plan9.old.go"},
		{"test_to_an_os_suffix_before_a_dot", testFile, "internal/x/x_plan9.v2_test.go"},
	} {
		t.Run("OC-75_a_rename_"+tt.name+"_is_no_pure_move", func(t *testing.T) {
			diff := moveDiff(movedA, yAfter) + pureRename(tt.from, tt.to)
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile),
				trailerOf("Test-First: none (pure move)"), diffReads(diff)...)
			wantBrokenFact(t, facts, err, "says pure move, but "+tt.from+" is renamed to "+tt.to+
				", which changes its kind, extension or build")
		})
	}
	t.Run("OC-74_a_rename_to_another_package_or_name_with_the_same_build_is_a_pure_move", func(t *testing.T) {
		diff := moveDiff(movedA, yAfter) + pureRename(wFile, "internal/y/w.go") +
			pureRename("internal/x/v_linux.go", "internal/x/u_linux.go") +
			pureRename("internal/x/t_windows_amd64.go", "internal/y/t_windows_amd64.go") + pureRename(faninJSON, "deploy/quill.json")
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile),
			trailerOf("Test-First: none (pure move)"),
			diffReads(diff, blob(mergeBase, srcFile, lines(xBefore)), blob(headSHA, yFile, lines(yAfter)),
				blob(headSHA, "internal/y/w.go", "package y\n"), blob(headSHA, "internal/x/u_linux.go", pkgLine+"\n"),
				blob(headSHA, "internal/y/t_windows_amd64.go", "package y\n"))...)
		wantExempt(t, facts, err, "pure move")
	})
}

// TestOrderExemptImportsOC75 covers SCENARIOS OC-74/OC-75: blank and dot imports count as moved lines, and an import
// path changed under the same name is no pure move.
func TestOrderExemptImportsOC75(t *testing.T) {
	pureMove := trailerOf("Test-First: none (pure move)")
	withImport := func(imp ...string) []string {
		return append(append([]string{pkgLine, ""}, imp...), "", funcA, returnOne, "}")
	}
	for _, tt := range []struct{ name, imp, want string }{
		{"blank", `import _ "embed"`, `internal/x adds or removes the blank import "embed"`},
		{"dot", `import . "strings"`, "internal/x/y.go has a dot import"},
	} {
		t.Run("OC-75_an_added_"+tt.name+"_import_is_no_pure_move", func(t *testing.T) {
			y := withImport(tt.imp)
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
				diffReads(moveDiff(movedA, y), blob(mergeBase, srcFile, lines(xBefore)),
					blob(headSHA, yFile, lines(y)))...)
			wantBrokenFact(t, facts, err, tt.want)
		})
	}
	t.Run("OC-74_a_blank_import_moved_into_a_group_is_a_pure_move", func(t *testing.T) {
		x := withImport(`import _ "embed"`)
		y := withImport("import (", "\t_ \"embed\"", ")")
		diff := fileDiff(srcFile, srcFile, x, nil) + fileDiff(yFile, yFile, nil, y)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(diff, blob(mergeBase, srcFile, lines(x)), blob(headSHA, yFile, lines(y)))...)
		wantExempt(t, facts, err, "pure move")
	})
	for _, tt := range []struct{ name, from, to, want string }{
		{"a_path", `import "crypto/rand"`, `import "math/rand"`, `"math/rand" in place of "crypto/rand"`},
		{"an_aliased_path", `import r "crypto/rand"`, `import r "math/rand"`, `"math/rand" in place of "crypto/rand"`},
		{"a_major_version_element", `import "crypto/rand"`, `import "math/rand/v2"`,
			`"math/rand/v2" in place of "crypto/rand"`},
		{"a_gopkg_version", `import "gopkg.in/yaml.v2"`, `import "gopkg.in/yaml.v3"`,
			`"gopkg.in/yaml.v3" in place of "gopkg.in/yaml.v2"`},
	} {
		t.Run("OC-75_"+tt.name+"_changed_under_the_same_name_is_no_pure_move", func(t *testing.T) {
			before, after := withImport(tt.from), withImport(tt.to)
			diff := "diff --git a/" + srcFile + " b/" + srcFile + "\nindex 1..2 100644\n--- a/" + srcFile +
				"\n+++ b/" + srcFile + "\n@@ -3 +3 @@\n-" + tt.from + "\n+" + tt.to + "\n"
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile}, goReads(srcFile), pureMove,
				diffReads(diff, blob(mergeBase, srcFile, lines(before)), blob(headSHA, srcFile, lines(after)))...)
			wantBrokenFact(t, facts, err, "internal/x/x.go imports "+tt.want)
		})
	}
}

// TestOrderExemptTrailersOC74 covers SCENARIOS OC-74: the oldest accepted trailer is proved, and a path with a space
// is read without git's closing tab.
func TestOrderExemptTrailersOC74(t *testing.T) {
	t.Run("OC-74_the_oldest_accepted_trailer_of_several_commits_is_proved", func(t *testing.T) {
		const configSHA = "2222222222222222"
		log := testutil.Reply{Stdout: "\x1e" + moveSHA + "\nfix: a\n\nTest-First: none (pure refactor)\n" +
			"\x1e" + configSHA + "\nchore: b\n\nTest-First: none (config only)\n" +
			"\x1e3333333333333333\nrefactor: c\n\nTest-First: none (pure move)\n"}
		facts, err := exemptFacts(t, newForge(nil), []string{faninJSON}, nil, log,
			diffReads(fileDiff(faninJSON, faninJSON, nil, []string{"{}"}))...)
		if err != nil {
			t.Fatalf("Facts: %v", err)
		}
		if len(facts) != 1 || !facts[0].Pass || !strings.Contains(facts[0].Reason,
			"exempt by the Test-First: none (config only) trailer of "+configSHA[:12]) {
			t.Errorf("facts = %+v, want a passing fact exempt by the config only trailer of %s", facts, configSHA)
		}
	})
	t.Run("OC-74_a_config_file_with_a_space_in_its_path_is_config_only", func(t *testing.T) {
		file := "deploy/my fanin.json"
		diff := "diff --git a/" + file + " b/" + file + "\nindex 1..2 100644\n--- a/" + file + "\t\n+++ b/" + file +
			"\t\n@@ -1 +1 @@\n-{}\n+{\"a\": 1}\n"
		facts, err := exemptFacts(t, newForge(nil), []string{file}, nil, trailerOf("Test-First: none (config only)"),
			diffReads(diff)...)
		wantExempt(t, facts, err, "config only")
	})
}

// TestOrderExemptHeaderOC75 covers SCENARIOS OC-74/OC-75: comments outside declarations (a cgo preamble, a
// //go:debug or //go:build line) and raw strings are code, compared as whole texts.
func TestOrderExemptHeaderOC75(t *testing.T) {
	pureMove := trailerOf("Test-First: none (pure move)")
	inGroup := func(n string) string {
		return "package x\n\nimport (\n\t\"fmt\"\n\n\t// #define N " + n + "\n\t\"C\"\n)\n"
	}
	notAdded := ", which is not added unchanged in the same package and build"
	above := func(l string) string {
		return "internal/x/x.go changes " + strconv.Quote(l) + " above its package clause, which sets its build and directives"
	}
	for _, tt := range []struct {
		name, diff, want string
		blobs            []read
	}{
		{"a_changed_cgo_preamble", edited(srcFile, "@@ -3 +3 @@\n-// #define N 1\n+// #define N 2\n"),
			`internal/x/x.go removes "// #define N 1"` + notAdded,
			[]read{blob(mergeBase, srcFile, "package x\n\n// #define N 1\nimport \"C\"\n"),
				blob(headSHA, srcFile, "package x\n\n// #define N 2\nimport \"C\"\n")}},
		{"a_changed_cgo_preamble_in_an_import_group",
			edited(srcFile, "@@ -6 +6 @@\n-\t// #define N 1\n+\t// #define N 2\n"),
			`internal/x/x.go removes "// #define N 1"` + notAdded,
			[]read{blob(mergeBase, srcFile, inGroup("1")), blob(headSHA, srcFile, inGroup("2"))}},
		{"an_added_go_debug_line", edited(srcFile, "@@ -0,0 +1 @@\n+//go:debug panicnil=1\n"),
			above("//go:debug panicnil=1"),
			[]read{blob(headSHA, srcFile, "//go:debug panicnil=1\npackage x\n\nfunc A() {}\n")}},
		{"a_removed_go_debug_line", edited(srcFile, "@@ -1 +0,0 @@\n-//go:debug panicnil=1\n"),
			above("//go:debug panicnil=1"),
			[]read{blob(mergeBase, srcFile, "//go:debug panicnil=1\npackage x\n\nfunc A() {}\n")}},
		{"a_changed_go_debug_line", edited(srcFile, "@@ -1 +1 @@\n-//go:debug panicnil=1\n+//go:debug panicnil=0\n"),
			above("//go:debug panicnil=1"),
			[]read{blob(mergeBase, srcFile, "//go:debug panicnil=1\npackage x\n")}},
		{"a_changed_build_line_above_the_package_clause",
			edited(srcFile, "@@ -1 +1 @@\n-//go:build linux\n+//go:build darwin\n"),
			above("//go:build linux"),
			[]read{blob(mergeBase, srcFile, "//go:build linux\npackage x\n")}},
		{"a_blank_line_added_in_a_raw_string", edited(srcFile, "@@ -3,0 +4 @@\n+\n"),
			"internal/x/x.go changes part of \"var s = `a\"",
			[]read{blob(headSHA, srcFile, "package x\n\nvar s = `a\n\nb`\n")}},
		{"trailing_white_space_added_in_a_raw_string",
			edited(srcFile, "@@ -3,2 +3,2 @@\n-var s = `a\n-b`\n+var s = `a \n+b`\n"),
			"internal/x/x.go removes \"var s = `a\"" + notAdded,
			[]read{blob(mergeBase, srcFile, "package x\n\nvar s = `a\nb`\n"),
				blob(headSHA, srcFile, "package x\n\nvar s = `a \nb`\n")}},
	} {
		t.Run("OC-75_"+tt.name+"_is_no_pure_move", func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
				diffReads(tt.diff, tt.blobs...)...)
			wantBrokenFact(t, facts, err, "says pure move, but "+tt.want)
		})
	}
	t.Run("OC-74_a_whole_file_with_its_preamble_and_directives_moved_in_its_package_is_a_pure_move", func(t *testing.T) {
		file := []string{"//go:build linux", "", "//go:debug panicnil=1", pkgLine, "", "// #define N 1",
			`import "C"`, "", emptyA}
		diff := fileDiff(srcFile, srcFile, file, nil) + fileDiff(yFile, yFile, nil, file)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(diff, blob(mergeBase, srcFile, lines(file)), blob(headSHA, yFile, lines(file)))...)
		wantExempt(t, facts, err, "pure move")
	})
}

// TestOrderExemptRefusedOC75 covers SCENARIOS OC-75: what the proof cannot decide from the parsed files is refused:
// initialisation order, a //line directive, and an import that does not come with the code that uses it.
func TestOrderExemptRefusedOC75(t *testing.T) {
	pureMove := trailerOf("Test-First: none (pure move)")
	order := ", whose initialisation order is behaviour"
	for _, tt := range []struct {
		name, diff, want string
		blobs            []read
	}{
		{"swapped_package_vars_with_initialisers",
			edited(srcFile, "@@ -3 +2,0 @@\n-var first = next()\n@@ -4,0 +4 @@\n+var first = next()\n"),
			`internal/x/x.go moves "var first = next()"` + order,
			[]read{blob(mergeBase, srcFile, "package x\n\nvar first = next()\nvar second = next()\n")}},
		{"a_renamed_file_with_func_init", pureRename(wFile, "internal/x/v.go"),
			`internal/x/w.go is renamed to internal/x/v.go and holds "func init() {}"` + order,
			[]read{blob(headSHA, "internal/x/v.go", "package x\n\nfunc init() {}\n")}},
		{"a_renamed_file_with_an_initialised_var", pureRename(wFile, "internal/x/v.go"),
			`internal/x/w.go is renamed to internal/x/v.go and holds "var a = f()"` + order,
			[]read{blob(headSHA, "internal/x/v.go", "package x\n\nvar a = f()\n")}},
		{"an_import_replaced_by_a_package_of_another_path",
			edited(srcFile, "@@ -3 +3 @@\n-import \"crypto/rand\"\n+import \"example.com/m/weak\"\n"),
			`internal/x/x.go replaces the import "crypto/rand" by "example.com/m/weak"`,
			[]read{blob(mergeBase, srcFile, "package x\n\nimport \"crypto/rand\"\n"),
				blob(headSHA, srcFile, "package x\n\nimport \"example.com/m/weak\"\n")}},
		{"a_changed_body_in_a_file_with_a_line_directive",
			edited(srcFile, "@@ -5 +5 @@\n-\tcheck()\n+\tdel()\n"),
			"internal/x/x.go has a //line directive",
			[]read{blob(mergeBase, srcFile, "package x\n\n//line a.go:1\nfunc A() {\n\tcheck()\n}\n")}},
		{"a_declaration_moved_into_a_file_with_an_import_the_source_lacks",
			modified(srcFile, movedA) + edited(yFile, "@@ -4,0 +5,3 @@\n+func A() int {\n+\treturn 1\n+}\n"),
			`internal/x/y.go imports "os", which no file its code moves from imports`,
			[]read{blob(mergeBase, srcFile, lines(xBefore)),
				blob(headSHA, yFile, "package x\n\nimport \"os\"\n\nfunc A() int {\n\treturn 1\n}\n\nvar _ = os.Args\n")}},
		{"declarations_of_two_files_moved_into_one",
			fileDiff(srcFile, srcFile, []string{pkgLine, "", emptyA}, nil) +
				fileDiff(wFile, wFile, []string{pkgLine, "", "func B() {}"}, nil) +
				fileDiff(yFile, yFile, nil, []string{pkgLine, "", emptyA, "", "func B() {}"}),
			"internal/x moves declarations out of more than one file: internal/x/x.go, internal/x/w.go",
			[]read{blob(mergeBase, srcFile, "package x\n\nfunc A() {}\n"), blob(mergeBase, wFile, "package x\n\nfunc B() {}\n"),
				blob(headSHA, yFile, "package x\n\nfunc A() {}\n\nfunc B() {}\n")}},
	} {
		t.Run("OC-75_"+tt.name+"_is_no_pure_move", func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
				diffReads(tt.diff, tt.blobs...)...)
			wantBrokenFact(t, facts, err, "says pure move, but "+tt.want)
		})
	}
	t.Run("OC-74_a_constant_package_var_moved_to_another_file_is_a_pure_move", func(t *testing.T) {
		x := []string{pkgLine, "", "var n = (1 + -2)", "", "var s string"}
		y := []string{pkgLine, "", "var n = (1 + -2)"}
		diff := edited(srcFile, "@@ -3,2 +2,0 @@\n-var n = (1 + -2)\n-\n") + fileDiff(yFile, yFile, nil, y)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(diff, blob(mergeBase, srcFile, lines(x)), blob(headSHA, yFile, lines(y)))...)
		wantExempt(t, facts, err, "pure move")
	})
}
