package digest_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
			[]string{"github.com/polandy/fanin/internal/gate.TestGate", "github.com/polandy/fanin/internal/sched.TestSched"},
			[]string{"test / Run tests", "lint / golangci-lint"}},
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
		for _, want := range []string{"test / Run tests", "github.com/polandy/fanin/internal/gate.TestGate",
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
