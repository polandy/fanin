package review_test

import (
	"context"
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
	zFile        = "internal/x/z.go"
	movedTest    = "internal/x/y_test.go"
	reasonMove   = "pure move"
	reasonConfig = "config only"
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
	xBefore = []string{"package x", "", `import "fmt"`, "", "func A() int {", "\treturn 1", "}", "",
		"func B() { fmt.Println() }"}
	xAfter = []string{"package x", "", `import "fmt"`, "", "func B() { fmt.Println() }"}
	yAfter = []string{"package x", "", "func A() int {", "\treturn 1", "}"}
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

var movedA = []string{"func A() int {", "\treturn 1", "}", ""}

// TestOrderExemptOC74 covers SCENARIOS OC-74: a proved Test-First trailer makes the order exempt.
func TestOrderExemptOC74(t *testing.T) {
	t.Run("OC-74_a_moved_function_with_unchanged_tests_and_the_trailer_is_exempt", func(t *testing.T) {
		diff := moveDiff(movedA, yAfter) + pureRename(testFile, movedTest)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile, movedTest}, goReads(srcFile),
			trailerOf("Test-First: none (pure move)"),
			diffReads(diff, blob(mergeBase, srcFile, lines(xBefore)), blob(headSHA, yFile, lines(yAfter)))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_a_config-only_PR_with_the_trailer_is_exempt", func(t *testing.T) {
		files := []string{"deploy/fanin.json", "deploy/quill.ini", specFile}
		diff := fileDiff(files[0], files[0], []string{`"a": 1`}, []string{`"a": 2`}) +
			fileDiff(files[1], files[1], nil, []string{"[quill]"}) + fileDiff(specFile, specFile, nil, []string{"x"})
		facts, err := exemptFacts(t, newForge(nil), files, nil, trailerOf("Test-First: none (config only)"),
			diffReads(diff)...)
		wantExempt(t, facts, err, "config only")
	})
	t.Run("OC-74_a_file_split_in_two_is_a_pure_move", func(t *testing.T) {
		zAfter := []string{"package x", "", "import (", "\t\"fmt\"", ")", "", "func B() { fmt.Println() }"}
		diff := fileDiff(srcFile, srcFile, xBefore, nil) + fileDiff(yFile, yFile, nil, yAfter) +
			fileDiff(zFile, zFile, nil, zAfter)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile, zFile}, goReads(srcFile),
			trailerOf("Test-First: none (pure move)"),
			diffReads(diff, blob(mergeBase, srcFile, lines(xBefore)), blob(headSHA, yFile, lines(yAfter)),
				blob(headSHA, zFile, lines(zAfter)))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_the_prompt_states_exempt_as_a_fact", func(t *testing.T) {
		files := []string{"deploy/fanin.json"}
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
		{"adds", movedA, append(slicesClone(yAfter), "\tlog()"), "internal/x/y.go adds a line that was not removed"},
		{"drops", append(slicesClone(movedA), "func C() {}"), yAfter,
			"internal/x/x.go removes a line that was not added"},
		{"changes", movedA, []string{"package x", "func A() int {", "\treturn 2", "}"},
			"internal/x/x.go removes a line that was not added"},
		{"renames_an_identifier", movedA, []string{"package x", "func AA() int {", "\treturn 1", "}"},
			"internal/x/x.go removes a line that was not added"},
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
			facts, err := exemptFacts(t, newForge(nil), []string{"deploy/fanin.json"}, nil,
				trailerOf("Test-First: none ("+tt.reason+")"), diffReads(quoted)...)
			wantBrokenFact(t, facts, err, "says "+tt.reason+", but a file with a quoted path changes")
		})
	}
	t.Run("OC-75_a_go_file_that_does_not_parse_keeps_its_package_line", func(t *testing.T) {
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(moveDiff(movedA, yAfter), xBlob, blob(headSHA, yFile, "package x\nimport (\n"))...)
		wantBrokenFact(t, facts, err, `internal/x/y.go adds a line that was not removed: "package x"`)
	})
	t.Run("OC-75_a_config_only_PR_with_a_test_file_is_not_exempt", func(t *testing.T) {
		diff := fileDiff("deploy/fanin.json", "deploy/fanin.json", nil, []string{"{}"}) +
			fileDiff(testFile, testFile, nil, []string{"package x"})
		facts, err := exemptFacts(t, newForge(nil), []string{"deploy/fanin.json"}, nil,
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
	for _, tt := range []struct{ name, line, text string }{
		{"pure_refactor", "Test-First: none (pure refactor)", "pure refactor"},
		{"an_empty_reason", "Test-First: none ()", ""},
		{"no_reason", "Test-First: none", ""},
		{"an_upper_case_reason", "Test-First: none (Pure Move)", "Pure Move"},
	} {
		t.Run("OC-75_"+tt.name+"_is_broken", func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{"deploy/fanin.json"}, nil, trailerOf(tt.line))
			wantBrokenFact(t, facts, err, `reason "`+tt.text+`" is not accepted; use pure move or config only, `+
				"or commit the failing test first")
		})
	}
	t.Run("OC-75_a_trailer_in_the_PR_body_only_is_broken", func(t *testing.T) {
		f := newForge(nil)
		f.pr.Body = "Test-First: none (config only)"
		facts, err := exemptFacts(t, f, []string{"deploy/fanin.json"}, nil, trailerOf("no trailer here"))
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
