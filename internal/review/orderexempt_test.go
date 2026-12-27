package review_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	moveSHA    = "1111111111111111"
	mergeBase  = "feedfacefeedface"
	yFile      = "internal/x/y.go"
	wFile      = "internal/x/w.go"
	zFile      = "internal/x/z.go"
	movedTest  = "internal/x/y_test.go"
	reasonMove = "pure move"
	faninJSON  = "deploy/fanin.json"
	returnOne  = "\treturn 1"
	funcA      = "func A() int {"
	pkgLine    = "package x"
	funcB      = "func B() { fmt.Println() }"
	emptyA     = "func A() {}"
	xRemoves   = "internal/x/x.go removes "
	pkgJSON    = "package.json"
)

var (
	trailerArgv   = git(noReplace, "log", "-z", "--reverse", "--first-parent", "--no-merges", "--format=%H%n%B", "origin/main.."+headSHA)
	mergeBaseArgv = git(noReplace, "merge-base", "origin/main", headSHA)
	prDiffArgv    = git(append(diffFlags(), mergeBase, headSHA)...)
)

// noReplace keeps a local replace ref from changing what the proof reads (GD-16).
const noReplace = "--no-replace-objects"

// diffFlags is the diff of the proof, which no git config key changes (GD-16).
func diffFlags() []string {
	return []string{noReplace, gitDiff, "--no-color", "--no-ext-diff", "--no-textconv", "--no-relative", "--submodule=short",
		"--diff-algorithm=myers", "--src-prefix=a/", "--dst-prefix=b/", "--find-renames", "--unified=0",
		"--inter-hunk-context=0"}
}

// git is the argv of a git query in the fixture repo.
func git(args ...string) []string { return append([]string{gitBin, "-C", repoDir}, args...) }

func blobArgv(rev, file string) []string { return git(noReplace, "cat-file", "blob", rev+":"+file) }

// trailerOf is the trailer log of one commit whose message carries the lines.
func trailerOf(lines ...string) testutil.Reply {
	return testutil.Reply{Stdout: moveSHA + "\nrefactor: move\n\n" + strings.Join(lines, "\n") + "\n\x00"}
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
	s := newSetup(rr, f)
	s.runner = rr // the proof's own merge-base read goes to rr, not to the instruction step's fake
	_, facts, err := s.reviewer().Facts(context.Background(), request())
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

var (
	movedA = []string{funcA, returnOne, "}", ""}
	// xAfterRead is x.go at the head once func A moved out.
	xAfterRead = blob(headSHA, srcFile, lines([]string{pkgLine, "", `import "fmt"`, "", funcB}))
)

// TestOrderExemptOC74 covers SCENARIOS OC-74: a proved Test-First: none (pure move) trailer makes the order exempt.
func TestOrderExemptOC74(t *testing.T) {
	pureMove := trailerOf("Test-First: none (pure move)")
	t.Run("OC-74_a_plain_same-package_move_is_exempt", func(t *testing.T) {
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(moveDiff(movedA, yAfter), blob(mergeBase, srcFile, lines(xBefore)),
				xAfterRead, blob(headSHA, yFile, lines(yAfter)))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_the_push_check_of_VF-63_proves_the_same_trailer", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(logArgv, logOf([]string{srcFile, yFile}))
		reads := append(goReads(srcFile), read{trailerArgv, pureMove})
		reads = append(reads, diffReads(moveDiff(movedA, yAfter), blob(mergeBase, srcFile, lines(xBefore)),
			xAfterRead, blob(headSHA, yFile, lines(yAfter)))...)
		for _, q := range reads {
			rr.Expect(q.argv, q.reply)
		}
		fact, err := review.TestFirst(context.Background(), rr, repoDir, baseBranch, headSHA)
		rr.Done()
		wantExempt(t, []model.Fact{fact}, err, "pure move")
	})
	t.Run("OC-74_a_move_with_a_changed_doc_beside_it_is_exempt", func(t *testing.T) {
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(moveDiff(movedA, yAfter)+fileDiff(specFile, specFile, nil, []string{"x"}),
				blob(mergeBase, srcFile, lines(xBefore)), xAfterRead, blob(headSHA, yFile, lines(yAfter)))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_a_file_split_in_two_is_a_pure_move", func(t *testing.T) {
		zAfter := []string{pkgLine, "", "import (", "\t\"fmt\"", ")", "", funcB}
		diff := fileDiff(srcFile, srcFile, xBefore, nil) + fileDiff(yFile, yFile, nil, yAfter) +
			fileDiff(zFile, zFile, nil, zAfter)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile, zFile}, goReads(srcFile), pureMove,
			diffReads(diff, blob(mergeBase, srcFile, lines(xBefore)), blob(headSHA, yFile, lines(yAfter)),
				blob(headSHA, zFile, lines(zAfter)))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_a_type_its_method_and_a_const_moved_with_their_docs_are_a_pure_move", func(t *testing.T) {
		moved := []string{"// T is a number.", "type T int", "", "// String names T.",
			"func (T) String() string { return \"t\" }", "", "const c = 1"}
		x := append([]string{pkgLine, ""}, moved...)
		y := append([]string{pkgLine, ""}, moved...)
		diff := fileDiff(srcFile, srcFile, x, nil) + fileDiff(yFile, yFile, nil, y)
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(diff, blob(mergeBase, srcFile, lines(x)), blob(headSHA, yFile, lines(y)))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_a_whole-file_rename_in_its_directory_is_a_pure_move", func(t *testing.T) {
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), pureMove,
			diffReads(pureRename(wFile, "internal/x/v.go"), blob(mergeBase, wFile, "package x\n\nfunc B() {}\n"),
				blob(headSHA, "internal/x/v.go", "package x\n\nfunc B() {}\n"))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_a_declaration_reordered_in_its_file_is_a_pure_move", func(t *testing.T) {
		before := "// Package x is x.\npackage x\n\n// A is one.\nfunc A() int {\n\treturn 1\n}\n\nfunc B() {}\n"
		after := "// Package x is x.\npackage x\n\nfunc B() {}\n\n// A is one.\nfunc A() int {\n\treturn 1\n}\n"
		diff := edited(srcFile, "@@ -4,5 +3,0 @@\n-// A is one.\n-func A() int {\n-\treturn 1\n-}\n-\n"+
			"@@ -9,0 +5,5 @@\n+\n+// A is one.\n+func A() int {\n+\treturn 1\n+}\n")
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile}, goReads(srcFile), pureMove,
			diffReads(diff, blob(mergeBase, srcFile, before), blob(headSHA, srcFile, after))...)
		wantExempt(t, facts, err, "pure move")
	})
	t.Run("OC-74_the_prompt_states_exempt_as_a_fact", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, logOf([]string{srcFile, yFile}))
		for _, q := range goReads(srcFile) {
			rr.Expect(q.argv, q.reply)
		}
		rr.Expect(trailerArgv, pureMove)
		for _, q := range diffReads(moveDiff(movedA, yAfter), blob(mergeBase, srcFile, lines(xBefore)), xAfterRead,
			blob(headSHA, yFile, lines(yAfter)))[1:] {
			rr.Expect(q.argv, q.reply)
		}
		rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
		rr.Expect(removeArgv, testutil.Reply{})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		s := newSetup(rr, f)
		s.runner = &instructionGit{Runner: rr, forge: f, base: mergeBase + "\n"} // it answers every merge-base read
		if _, err := s.reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		p := promptOf(t, rr, 0)
		for _, want := range []string{"Test-first order: exempt", "pure move", "do not report the order"} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt lacks %q", want)
			}
		}
		if strings.Contains(p, isBroken) {
			t.Errorf("prompt calls an exempt order broken")
		}
	})
	t.Run("OC-74_the_oldest_accepted_trailer_of_several_commits_is_proved", func(t *testing.T) {
		const moveSHA2 = "2222222222222222"
		log := testutil.Reply{Stdout: moveSHA + "\nfix: a\n\nTest-First: none (config only)\n\x00" +
			moveSHA2 + "\nrefactor: b\n\nTest-First: none (pure move)\n\x00"}
		facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile), log,
			diffReads(moveDiff(movedA, yAfter), blob(mergeBase, srcFile, lines(xBefore)),
				xAfterRead, blob(headSHA, yFile, lines(yAfter)))...)
		if err != nil {
			t.Fatalf("Facts: %v", err)
		}
		if len(facts) != 1 || !facts[0].Pass || !strings.Contains(facts[0].Reason,
			"exempt by the Test-First: none (pure move) trailer of "+moveSHA2[:12]) {
			t.Errorf("facts = %+v, want a passing fact exempt by the pure move trailer of %s", facts, moveSHA2)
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

// TestOrderExemptTrailerOC75 covers SCENARIOS OC-75: a trailer other than Test-First: none (pure move) in column 0
// of a commit message is refused, and a failing git read is an error.
func TestOrderExemptTrailerOC75(t *testing.T) {
	notAccepted := func(text string) string {
		return `reason "` + text + `" is not accepted; use pure move, or commit the failing test first`
	}
	notForm := func(rest string) string {
		return `the trailer "Test-First: ` + rest + `" is not accepted; write Test-First: none (pure move), or ` +
			"commit the failing test first"
	}
	for _, tt := range []struct{ name, line, want string }{
		{"config_only", "Test-First: none (config only)", notAccepted("config only")},
		{"pure_refactor", "Test-First: none (pure refactor)", notAccepted("pure refactor")},
		{"an_empty_reason", "Test-First: none ()", notAccepted("")},
		{"no_reason", "Test-First: none", notForm("none")},
		{"a_reason_without_none_and_parentheses", "Test-First: pure move", notForm("pure move")},
		{"a_reason_without_parentheses", "Test-First: none pure move", notForm("none pure move")},
		{"an_upper_case_reason", "Test-First: none (Pure Move)", notAccepted("Pure Move")},
	} {
		t.Run("OC-75_"+tt.name+"_is_broken", func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{pkgJSON}, nil, trailerOf(tt.line))
			wantBrokenFact(t, facts, err, tt.want)
		})
	}
	for _, tt := range []struct{ name, trailer string }{
		{"a_trailer_in_the_PR_body_only", "no trailer here"},
		{"an_indented_trailer", "  Test-First: none (pure move)"},
	} {
		t.Run("OC-75_"+tt.name+"_is_broken", func(t *testing.T) {
			f := newForge(nil)
			f.pr.Body = "Test-First: none (pure move)"
			facts, err := exemptFacts(t, f, []string{pkgJSON}, nil, trailerOf(tt.trailer))
			wantBrokenFact(t, facts, err, "no commit changes test files")
			if len(facts) == 1 && strings.Contains(facts[0].Reason, "exempt") {
				t.Errorf("reason %q claims an exemption", facts[0].Reason)
			}
		})
	}
	pureMove := trailerOf("Test-First: none (pure move)")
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
			diffReads(moveDiff(movedA, yAfter), blob(mergeBase, srcFile, lines(xBefore)), xAfterRead,
				read{blobArgv(headSHA, yFile), gitFailure})},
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
