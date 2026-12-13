package digest_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/digest"
)

// coverageErrors are the two per-file threshold failures of coverageLog.
var coverageErrors = []string{
	"ERROR: Coverage for branches (50%) does not meet \"src/a.ts\" threshold (75%)",
	"ERROR: Coverage for branches (60%) does not meet \"src/b.ts\" threshold (75%)",
}

// coverageLog is a vitest step whose tests all pass and whose coverage thresholds fail, coloured, with the
// coverage table after the errors.
var coverageLog = func() string {
	var b strings.Builder
	line := func(msg string) { fmt.Fprintf(&b, "TypeScript\tRun tests\t2026-12-13T10:00:00.1234567Z %s\n", msg) }
	line("\x1b[32m Test Files \x1b[39m 12 passed (12)")
	line("\x1b[32m      Tests \x1b[39m 140 passed (140)")
	for _, e := range coverageErrors {
		line("\x1b[31m" + e + "\x1b[39m")
	}
	for i := range 30 {
		line(fmt.Sprintf("  src/f%02d.ts | 100 | 100 | 100 | 100 |", i))
	}
	line("##[error]Process completed with exit code 1.")
	return b.String()
}()

// see SCENARIOS GH-75
func TestErrorLines(t *testing.T) {
	t.Run("GH-75_coverage_threshold_failures_are_kept_without_ansi_codes", func(t *testing.T) {
		d := digest.Parse(coverageLog)
		if len(d.Jobs) != 1 {
			t.Fatalf("jobs = %+v, want one", d.Jobs)
		}
		if diff := cmp.Diff(coverageErrors, d.Jobs[0].Errors); diff != "" {
			t.Errorf("errors (-want +got):\n%s", diff)
		}
		out := d.Render(digest.MaxBytes)
		for _, want := range coverageErrors {
			if !strings.Contains(out, want) {
				t.Errorf("digest = %q, want %q", out, want)
			}
		}
		if strings.Contains(out, "\x1b") || strings.Contains(out, "[39m") {
			t.Errorf("digest = %q, want the ANSI codes stripped", out)
		}
	})

	cases := []struct{ name, line, want string }{
		{"typescript_compiler", "src/a.ts(3,7): error TS2322: Type 'string' is not assignable to type 'number'.",
			"src/a.ts(3,7): error TS2322: Type 'string' is not assignable to type 'number'."},
		{"go_compiler", "internal/x/x.go:12:3: undefined: foo", "internal/x/x.go:12:3: undefined: foo"},
		{"eslint", "  12:5  error  'y' is assigned a value but never used  no-unused-vars",
			"12:5 error 'y' is assigned a value but never used no-unused-vars"},
		{"rustc", "error[E0308]: mismatched types", "error[E0308]: mismatched types"},
	}
	for _, tc := range cases {
		t.Run("GH-75_"+tc.name+"_errors_are_kept", func(t *testing.T) {
			d := digest.Parse("build\tcompile\t2026-12-13T10:00:00Z " + tc.line + "\n")
			if diff := cmp.Diff([]string{tc.want}, d.Jobs[0].Errors); diff != "" {
				t.Errorf("errors (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("GH-75_the_exit_code_line_and_passing_lines_are_no_errors", func(t *testing.T) {
		d := digest.Parse("t\ts\t2026-12-13T10:00:00Z ok all passed\nt\ts\t2026-12-13T10:00:00Z " +
			"##[error]Process completed with exit code 1.\n")
		if got := d.Jobs[0].Errors; len(got) != 0 {
			t.Errorf("errors = %q, want none", got)
		}
	})

	t.Run("GH-75_error_lines_are_bounded_and_distinct", func(t *testing.T) {
		var b strings.Builder
		for i := range digest.MaxErrors + 5 {
			fmt.Fprintf(&b, "t\ts\t2026-12-13T10:00:00Z ERROR: Coverage for lines (1%%) does not meet \"f%d\" threshold\n", i)
			fmt.Fprintf(&b, "t\ts\t2026-12-13T10:00:00Z ERROR: Coverage for lines (1%%) does not meet \"f%d\" threshold\n", i)
		}
		got := digest.Parse(b.String()).Jobs[0].Errors
		if len(got) != digest.MaxErrors || got[0] == got[1] {
			t.Errorf("errors = %q, want %d distinct lines", got, digest.MaxErrors)
		}
	})
}
