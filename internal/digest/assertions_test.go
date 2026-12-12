package digest_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/digest"
)

const cliTest = "tests/Unit/CliTest.php"

// gotestTests are the failing tests of gotest.log.
var gotestTests = []string{"github.com/polandy/fanin/internal/gate.TestGate", "github.com/polandy/fanin/internal/sched.TestSched"}

// see SCENARIOS GH-52
func TestAssertions(t *testing.T) {
	tests := []struct {
		name       string
		sample     string
		wantTests  []string
		wantFiles  []string
		want, omit []string
	}{
		{"phpunit_names_each_test_and_its_expected_actual_diff", "phpunit.log",
			[]string{`Tests\Unit\CliTest::testUsage`, `Tests\Unit\CliTest::testUsageHelp`,
				`Tests\Unit\CliTest::testUsageError`},
			[]string{cliTest},
			[]string{"-'Usage: honeycomb [options]'", "+'usage: honeycomb [options]'", "+'usage: honeycomb help'",
				`Failed asserting that 'usage: x' contains "Usage:".`},
			[]string{"Tests: 120, Assertions: 300"}},
		{"jest_names_the_test_and_its_expected_and_received_lines", "jest.log",
			[]string{"CLI › prints usage"},
			[]string{"src/cli.test.js"},
			[]string{`Expected: "Usage: foo"`, `Received: "usage: foo"`, "expect(received).toBe(expected)"},
			[]string{"> 13 |", "Test Suites:"}},
		{"go_test_keeps_the_file_line_messages_with_their_package", "gotest.log",
			gotestTests,
			[]string{"github.com/polandy/fanin/internal/gate/gate_test.go"},
			[]string{"gate_test.go:42: got red, want green"},
			nil},
	}
	for _, tc := range tests {
		t.Run("GH-52_"+tc.name, func(t *testing.T) {
			d := digest.Parse(sample(t, tc.sample))
			if diff := cmp.Diff(tc.wantTests, d.Tests()); diff != "" {
				t.Errorf("tests (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantFiles, d.Jobs[0].Files); diff != "" {
				t.Errorf("files (-want +got):\n%s", diff)
			}
			got := strings.Join(d.Jobs[0].Assertions, "\n")
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("assertions = %q, want %q", got, w)
				}
			}
			for _, o := range tc.omit {
				if strings.Contains(got, o) {
					t.Errorf("assertions = %q, want no %q", got, o)
				}
			}
			out := d.Render(digest.MaxBytes)
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("digest = %q, want the assertion line %q", out, w)
				}
			}
		})
	}

	t.Run("GH-52_a_digest_without_a_job_renders_nothing", func(t *testing.T) {
		if got := (digest.Digest{}).Render(digest.MaxBytes); got != "" {
			t.Errorf("Render = %q, want empty", got)
		}
	})

	t.Run("GH-52_an_oversized_log_keeps_the_first_failures_within_the_bounds", func(t *testing.T) {
		var b strings.Builder
		line := func(s string) { b.WriteString("test\tphpunit\t2026-12-07T09:00:00Z " + s + "\n") }
		line("There were 300 failures:")
		for i := range 300 {
			line(fmt.Sprintf(`%d) Tests\Unit\BigTest::testCase%d`, i+1, i))
			line("Failed asserting that two strings are identical.")
			for range 30 {
				line("-'" + strings.Repeat("expected ", 40) + "'")
			}
			line(cliTest + ":42")
		}
		line("FAILURES!")
		d := digest.Parse(b.String())
		if n := len(d.Jobs[0].Assertions); n > digest.MaxAssertLines {
			t.Errorf("assertion lines = %d, want at most %d", n, digest.MaxAssertLines)
		}
		for _, l := range d.Jobs[0].Assertions {
			if len(l) > digest.MaxLine+len("…") {
				t.Errorf("assertion line of %d bytes, want at most %d", len(l), digest.MaxLine)
			}
		}
		out := d.Render(digest.MaxBytes)
		if len(out) > digest.MaxBytes {
			t.Errorf("digest = %d bytes, want at most %d", len(out), digest.MaxBytes)
		}
		for _, w := range []string{"FAILED test / phpunit", `Tests\Unit\BigTest::testCase0`, "Failed asserting"} {
			if !strings.Contains(out, w) {
				t.Errorf("digest = %q, want %q kept", out, w)
			}
		}
	})
}
