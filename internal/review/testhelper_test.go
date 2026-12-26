package review_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	helperFile = "internal/logmsgtest/logmsgtest.go"
	helperSHA  = "1111111111111111"
	sourceSHA  = "2222222222222222"
)

var (
	modReply   = testutil.Reply{Stdout: helperSHA + ":go.mod:module example.com/m\n"}
	noMatch    = testutil.Reply{ExitCode: 1}
	pkgX       = testutil.Reply{Stdout: "package x\n"}
	gitFailure = testutil.Reply{ExitCode: 128, Stderr: "fatal: unable to read tree"}
)

func grepArgv(args ...string) []string {
	return append([]string{gitBin, "-C", repoDir, "grep", "--no-line-number", "--no-column", "--color=never"}, args...)
}

func modulesArgv(sha string) []string {
	return grepArgv("-E", "-e", "^module[[:space:]]", sha, "--", ":(glob)**/go.mod", ":(exclude)vendor")
}

func importArgv(sha, imp string, pathspec ...string) []string {
	return grepArgv(append([]string{"-q", "-F", "-e", `"` + imp + `"`, "-e", "`" + imp + "`", sha, "--"}, pathspec...)...)
}

func testImportsArgv(sha, imp, dir string) []string {
	return importArgv(sha, imp, "*_test.go", ":(exclude,glob)"+dir+"*_test.go", ":(exclude)vendor",
		":(exclude,glob)**/testdata/**")
}

func importsArgv(sha, imp string) []string {
	return importArgv(sha, imp, "*.go", ":(exclude)*_test.go", ":(exclude)vendor", ":(exclude,glob)**/testdata/**")
}

func packagesArgv(sha, dir string) []string {
	return grepArgv("-h", "-E", "-e", "^package[[:space:]]", sha, "--", ":(glob)"+dir+"*.go",
		":(exclude,glob)"+dir+"*_test.go")
}

// TestTestHelperPackageOC70 covers SCENARIOS OC-70: a test-only helper package counts as test code in the order.
func TestTestHelperPackageOC70(t *testing.T) {
	const imp = "example.com/m/internal/logmsgtest"
	type call struct {
		argv  []string
		reply testutil.Reply
	}
	helperFirst := logOf([]string{helperFile, "internal/x/x_test.go"}, []string{srcFile})
	xIsSource := call{packagesArgv(sourceSHA, "internal/x/"), pkgX}
	found := testutil.Reply{}
	mod := call{modulesArgv(helperSHA), modReply}
	byTests := call{testImportsArgv(helperSHA, imp, "internal/logmsgtest/"), found}
	notHere := call{importsArgv(helperSHA, imp), noMatch}
	notAtHead := call{importsArgv(headSHA, imp), noMatch}
	helperCalls := []call{mod, byTests, notHere, notAtHead, xIsSource}
	tests := []struct {
		name   string
		log    testutil.Reply
		calls  []call
		pass   bool
		logged bool
	}{
		{"imported_by_tests_only_is_test_code", helperFirst, helperCalls, true, false},
		{"imported_by_nothing_stays_source", helperFirst, []call{mod,
			{testImportsArgv(helperSHA, imp, "internal/logmsgtest/"), noMatch}, xIsSource}, false, false},
		{"imported_by_production_code_stays_source", helperFirst, []call{mod, byTests,
			{importsArgv(helperSHA, imp), found}, xIsSource}, false, false},
		{"wired_into_production_later_stays_source", helperFirst, []call{mod, byTests, notHere,
			{importsArgv(headSHA, imp), found}, xIsSource}, false, false},
		{"a_package_name_ending_in_testutil_counts", logOf([]string{"internal/fake/a.go"}, []string{srcFile}), []call{
			{packagesArgv(helperSHA, "internal/fake/"), testutil.Reply{Stdout: "package faketestutil // doc\n"}}, mod,
			{testImportsArgv(helperSHA, "example.com/m/internal/fake", "internal/fake/"), found},
			{importsArgv(helperSHA, "example.com/m/internal/fake"), noMatch},
			{importsArgv(headSHA, "example.com/m/internal/fake"), noMatch}, xIsSource}, true, false},
		{"the_nearest_module_names_the_import", logOf([]string{"tools/gen/gentest/a.go"}, []string{srcFile}), []call{
			{modulesArgv(helperSHA), testutil.Reply{Stdout: modReply.Stdout +
				helperSHA + ":tools/gen/go.mod:module \"example.com/gen\"\n"}},
			{testImportsArgv(helperSHA, "example.com/gen/gentest", "tools/gen/gentest/"), found},
			{importsArgv(helperSHA, "example.com/gen/gentest"), noMatch},
			{importsArgv(headSHA, "example.com/gen/gentest"), noMatch}, xIsSource}, true, false},
		{"unreadable_test_imports_stay_source", helperFirst, []call{mod,
			{testImportsArgv(helperSHA, imp, "internal/logmsgtest/"), gitFailure}}, false, true},
		{"unreadable_imports_stay_source", helperFirst, []call{mod, byTests,
			{importsArgv(helperSHA, imp), gitFailure}}, false, true},
		{"unreadable_head_imports_stay_source", helperFirst, []call{mod, byTests, notHere,
			{importsArgv(headSHA, imp), gitFailure}}, false, true},
		{"unreadable_modules_stay_source", helperFirst, []call{{modulesArgv(helperSHA), gitFailure}}, false, true},
		{"no_module_for_the_package_stays_source", helperFirst, []call{{modulesArgv(helperSHA), noMatch}}, false, true},
		{"unreadable_package_clause_stays_source", logOf([]string{srcFile}), []call{
			{packagesArgv(helperSHA, "internal/x/"), gitFailure}}, false, true},
		{"a_deleted_package_without_a_test_name_stays_source", logOf([]string{"main.go"}), []call{
			{packagesArgv(helperSHA, ""), noMatch}}, false, false},
	}
	for _, tt := range tests {
		t.Run("OC-70_"+tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(old) })
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(fetchArgv, testutil.Reply{})
			rr.Expect(logArgv, tt.log)
			for _, c := range tt.calls {
				rr.Expect(c.argv, c.reply)
			}
			if !tt.pass {
				// A broken order reads the diff of the first source file, the log's first file.
				rr.Expect(showArgv(helperSHA, strings.Split(tt.log.Stdout, "\n")[2]), found)
				rr.Expect(trailerArgv, testutil.Reply{})
			}
			_, facts, err := newSetup(rr, newForge(nil)).reviewer().Facts(context.Background(), request())
			if err != nil {
				t.Fatalf("Facts: %v", err)
			}
			rr.Done()
			if len(facts) != 1 || facts[0].Pass != tt.pass {
				t.Errorf("facts = %+v, want pass %t", facts, tt.pass)
			}
			if got := strings.Contains(logs.String(), "task_id="+reqTask); got != tt.logged {
				t.Errorf("logged = %t, want %t: %s", got, tt.logged, logs.String())
			}
		})
	}
}
