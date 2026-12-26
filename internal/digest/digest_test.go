package digest_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/digest"
)

func sample(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read sample %s: %v", name, err)
	}
	return string(b)
}

// see SCENARIOS GH-21
func TestParse(t *testing.T) {
	tests := []struct {
		name      string
		sample    string
		wantTests []string
		wantJobs  []string
	}{
		{"go_test_names_the_package_and_skips_subtests", "gotest.log",
			gotestTests,
			[]string{testJob, "lint / golangci-lint"}},
		{"pytest_summary_lines", "pytest.log",
			[]string{"tests/test_api.py::test_login", "tests/test_api.py::TestX::test_y"}, []string{"e2e / pytest"}},
		{"playwright_drops_the_line_and_column", "playwright.log",
			[]string{"tests/e2e/a.spec.ts › board › shows the card"}, []string{"web / playwright"}},
	}
	for _, tc := range tests {
		t.Run("GH-21_"+tc.name, func(t *testing.T) {
			d := digest.Parse(sample(t, tc.sample))
			if diff := cmp.Diff(tc.wantTests, d.Tests()); diff != "" {
				t.Errorf("tests (-want +got):\n%s", diff)
			}
			var jobs []string
			for _, j := range d.Jobs {
				jobs = append(jobs, j.Label())
			}
			if diff := cmp.Diff(tc.wantJobs, jobs); diff != "" {
				t.Errorf("jobs (-want +got):\n%s", diff)
			}
			if d.Unreadable != "" {
				t.Errorf("Unreadable = %q, want a readable digest", d.Unreadable)
			}
		})
	}

	t.Run("GH-21_a_long_excerpt_line_is_cut_on_a_rune_boundary", func(t *testing.T) {
		for pad := range 3 {
			line := strings.Repeat("x", pad) + strings.Repeat("─", digest.MaxLine)
			d := digest.Parse("--- FAIL: TestX (0.00s)\n    " + line + "\nFAIL\texample.com/p\t0.1s\n")
			out := d.Render(digest.MaxBytes)
			if !utf8.ValidString(out) {
				t.Errorf("pad %d: digest is not valid UTF-8: %q", pad, out)
			}
		}
	})

	t.Run("GH-21_a_lint_job_has_no_tests_but_an_excerpt", func(t *testing.T) {
		d := digest.Parse(sample(t, "gotest.log"))
		lint := d.Jobs[1]
		if len(lint.Tests) != 0 || !strings.Contains(lint.Excerpt, "unused variable y") {
			t.Errorf("lint job = %+v, want no tests and the lint line", lint)
		}
		if strings.Contains(lint.Excerpt, "2026-12-01") {
			t.Errorf("excerpt = %q, want the timestamps stripped", lint.Excerpt)
		}
	})

	t.Run("GH-21_a_log_without_the_job_columns_is_one_unnamed_job", func(t *testing.T) {
		d := digest.Parse("--- FAIL: TestX (0.00s)\nFAIL\texample.com/p\t0.1s\n")
		if diff := cmp.Diff([]string{"example.com/p.TestX"}, d.Tests()); diff != "" {
			t.Errorf("tests (-want +got):\n%s", diff)
		}
		if len(d.Jobs) != 1 || d.Jobs[0].Label() != "" {
			t.Errorf("jobs = %+v, want one unnamed job", d.Jobs)
		}
	})

	t.Run("GH-21_an_empty_log_is_unreadable", func(t *testing.T) {
		if d := digest.Parse("  \n"); d.Unreadable == "" {
			t.Errorf("digest = %+v, want Unreadable set", d)
		}
	})
}

// see SCENARIOS GH-21
func TestRender(t *testing.T) {
	t.Run("GH-21_the_digest_names_job_step_tests_and_excerpt", func(t *testing.T) {
		out := digest.Parse(sample(t, "gotest.log")).Render(digest.MaxBytes)
		for _, want := range []string{testJob, "github.com/polandy/fanin/internal/gate.TestGate",
			"got red, want green", "lint / golangci-lint"} {
			if !strings.Contains(out, want) {
				t.Errorf("digest = %q, want %q", out, want)
			}
		}
	})

	t.Run("GH-21_the_digest_stays_within_its_bound", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < 500; i++ {
			b.WriteString("test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestN" + strings.Repeat("x", 40) + "\n")
			b.WriteString("test\tRun tests\t2026-12-01T10:00:00Z " + strings.Repeat("noise ", 60) + "\n")
		}
		d := digest.Parse(b.String())
		if got := len(d.Tests()); got > digest.MaxTests {
			t.Errorf("tests = %d, want at most %d", got, digest.MaxTests)
		}
		if out := d.Render(digest.MaxBytes); len(out) > digest.MaxBytes {
			t.Errorf("digest = %d bytes, want at most %d", len(out), digest.MaxBytes)
		}
	})

	t.Run("GH-21_an_unreadable_log_produces_a_digest_that_says_so", func(t *testing.T) {
		out := digest.Unreadable(errors.New("gh down")).Render(digest.MaxBytes)
		if !strings.Contains(out, "unreadable") || !strings.Contains(out, "gh down") {
			t.Errorf("digest = %q, want it to say the log was unreadable and why", out)
		}
	})
}

const testJob = "test / Run tests"

const schedPkg = "github.com/polandy/fanin/internal/sched"

// see SCENARIOS GH-38
func TestTimeout(t *testing.T) {
	hung := []string{schedPkg + ".TestHungQueue", schedPkg + ".TestHungStore/sub"}

	t.Run("GH-38_a_go_test_timeout_names_the_running_tests_with_their_package", func(t *testing.T) {
		d := digest.Parse(sample(t, "timeout.log"))
		if diff := cmp.Diff(hung, d.Tests()); diff != "" {
			t.Errorf("tests (-want +got):\n%s", diff)
		}
		if len(d.Jobs) != 1 || d.Jobs[0].Kind != digest.KindTimeout {
			t.Fatalf("jobs = %+v, want one job of kind %q", d.Jobs, digest.KindTimeout)
		}
		if got := d.Jobs[0].Hung; len(got) != 2 || got[0].Duration != "9m59s" || got[1].Duration != "9m58s" {
			t.Errorf("hung = %+v, want both tests with their durations", got)
		}
	})

	t.Run("GH-38_the_headline_comes_first_and_the_excerpt_is_the_running_tests_block", func(t *testing.T) {
		d := digest.Parse(sample(t, "timeout.log"))
		out := d.Render(digest.MaxBytes)
		if len(out) > digest.MaxBytes {
			t.Errorf("digest = %d bytes, want at most %d", len(out), digest.MaxBytes)
		}
		first := strings.SplitN(out, "\n", 2)[0]
		for _, want := range []string{"10m0s", hung[0], "9m59s", hung[1]} {
			if !strings.Contains(first, want) {
				t.Errorf("first line = %q, want %q", first, want)
			}
		}
		if !strings.Contains(out, digest.SuspectTimeoutHint) {
			t.Errorf("digest = %q, want the timeout hint", out)
		}
		ex := d.Jobs[0].Excerpt
		if !strings.Contains(ex, "panic: test timed out after 10m0s") || !strings.Contains(ex, "running tests:") ||
			strings.Contains(ex, "goroutine") {
			t.Errorf("excerpt = %q, want the panic line and the running tests only", ex)
		}
	})

	t.Run("GH-38_a_fail_log_has_no_timeout_headline", func(t *testing.T) {
		d := digest.Parse(sample(t, "gotest.log"))
		if out := d.Render(digest.MaxBytes); strings.Contains(out, digest.SuspectTimeoutHint) || d.Jobs[0].Kind != digest.KindFail {
			t.Errorf("digest = %q, kind %q, want a plain fail", out, d.Jobs[0].Kind)
		}
	})

	t.Run("GH-38_a_tight_bound_still_names_the_hung_tests", func(t *testing.T) {
		out := digest.Parse(sample(t, "timeout.log")).Render(300)
		if len(out) > 300 || !strings.Contains(out, "TestHungQueue") {
			t.Errorf("digest = %q (%d bytes), want the hung test within 300 bytes", out, len(out))
		}
	})
}

// see SCENARIOS GH-38
func TestCause(t *testing.T) {
	logOf := func(tests ...string) string {
		var b strings.Builder
		for _, n := range tests {
			b.WriteString("--- FAIL: " + n + " (0.01s)\n")
		}
		return b.String() + "FAIL\texample.com/p\t0.1s\n"
	}
	key := func(tests ...string) string { return digest.Parse(logOf(tests...)).Cause().Key() }

	t.Run("GH-38_the_key_ignores_the_order_of_the_tests", func(t *testing.T) {
		if a, b := key("TestA", "TestB"), key("TestB", "TestA"); a != b {
			t.Errorf("keys %q and %q differ for the same tests", a, b)
		}
	})
	t.Run("GH-38_the_key_differs_for_another_test", func(t *testing.T) {
		if a, b := key("TestA", "TestB"), key("TestA", "TestC"); a == b {
			t.Errorf("key %q is equal for different tests", a)
		}
	})
	t.Run("GH-38_the_cause_names_checks_kind_and_sorted_tests", func(t *testing.T) {
		c := digest.Parse(sample(t, "timeout.log")).Cause()
		want := digest.Cause{Checks: []string{testJob}, Kind: digest.KindTimeout,
			Tests: []string{schedPkg + ".TestHungQueue", schedPkg + ".TestHungStore/sub"}}
		if diff := cmp.Diff(want, c); diff != "" {
			t.Errorf("cause (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-38_a_timeout_and_a_fail_of_the_same_test_have_different_keys", func(t *testing.T) {
		timeout := digest.Parse("panic: test timed out after 1m0s\n\trunning tests:\n\t\tTestA (59s)\nFAIL\texample.com/p\t60s\n")
		if a, b := timeout.Cause().Key(), key("TestA"); a == b {
			t.Errorf("key %q is equal for a timeout and a fail", a)
		}
	})
}

// see SCENARIOS GH-71
func TestLint(t *testing.T) {
	line := func(job, step, msg string) string { return job + "\t" + step + "\t2026-12-01T10:00:00Z " + msg + "\n" }
	t.Run("GH-71_findings_are_deduplicated_by_rule_and_message", func(t *testing.T) {
		log := line("lint", "golangci-lint", "a.go:3:2: use X instead (r1)") +
			line("lint", "golangci-lint", "b.go:9:1: use X instead (r1)") +
			line("lint", "golangci-lint", "b.go:10:1: use Z instead (r2)")
		got := digest.Parse(log).Lint(60)
		want := "a.go:3:2: use X instead (r1)\nb.go:10:1: use Z instead (r2)"
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("lint (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-71_the_cap_keeps_the_first_findings_and_counts_the_rest", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < 5; i++ {
			b.WriteString(line("lint", "golangci-lint", fmt.Sprintf("a.go:%d:1: msg %d (r)", i+1, i)))
		}
		got := digest.Parse(b.String()).Lint(2)
		want := "a.go:1:1: msg 0 (r)\na.go:2:1: msg 1 (r)\n… and 3 more findings"
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("lint (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-71_a_test_job_has_no_lint_findings", func(t *testing.T) {
		if got := digest.Parse(sample(t, "gotest.log")).Lint(60); !strings.Contains(got, "x.go:3:2: unused variable y (unused)") ||
			strings.Contains(got, "gate_test.go") {
			t.Errorf("lint = %q, want only the lint job's finding", got)
		}
	})
	t.Run("GH-71_a_log_without_findings_gives_nothing", func(t *testing.T) {
		if got := digest.Parse(line("lint", "golangci-lint", "level=error msg=boom")).Lint(60); got != "" {
			t.Errorf("lint = %q, want empty", got)
		}
	})
}

func TestSeeds(t *testing.T) {
	log := "test\tgo test\t2026-12-15T10:00:00.000Z -test.shuffle 1765792800123456789\n" +
		"test\tgo test\t2026-12-15T10:00:01.000Z --- FAIL: TestX (0.01s)\n" +
		"test\tgo test\t2026-12-15T10:00:02.000Z -test.shuffle 42\n" +
		"test\tgo test\t2026-12-15T10:00:03.000Z -test.shuffle 42\n" +
		"test\tgo test\t2026-12-15T10:00:04.000Z FAIL\tgithub.com/x/y\t0.1s\n"
	t.Run("TR-3_the_digest_names_each_shuffle_seed_of_a_failed_step_once", func(t *testing.T) {
		d := digest.Parse(log)
		if diff := cmp.Diff([]string{"1765792800123456789", "42"}, d.Jobs[0].Seeds); diff != "" {
			t.Errorf("seeds (-want +got):\n%s", diff)
		}
		if out := d.Render(digest.MaxBytes); !strings.Contains(out, "seeds: -test.shuffle 1765792800123456789, -test.shuffle 42") {
			t.Errorf("digest = %q, want the seeds line", out)
		}
	})
	t.Run("TR-3_a_log_without_shuffle_has_no_seeds_line", func(t *testing.T) {
		d := digest.Parse(sample(t, "gotest.log"))
		if out := d.Render(digest.MaxBytes); len(d.Jobs[0].Seeds) != 0 || strings.Contains(out, "seeds:") {
			t.Errorf("digest = %q, seeds %v, want none", out, d.Jobs[0].Seeds)
		}
	})
}

// see SCENARIOS GH-101
func TestParseCutLog(t *testing.T) {
	const log = "test\tgo test\t2026-12-07T09:00:00Z --- FAIL: TestX (0.01s)\n"
	t.Run("GH-101_the_cut_mark_is_reported_and_adds_no_job", func(t *testing.T) {
		whole, cut := digest.Parse(log), digest.Parse(digest.CutMark+log)
		if whole.Cut || !cut.Cut {
			t.Errorf("Cut = %t for a whole log and %t for a cut one, want false and true", whole.Cut, cut.Cut)
		}
		if diff := cmp.Diff(whole.Jobs, cut.Jobs); diff != "" {
			t.Errorf("jobs of the cut log (-whole +cut):\n%s", diff)
		}
	})
}
