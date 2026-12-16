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

// see SCENARIOS GH-76
func TestErrorLines(t *testing.T) {
	t.Run("GH-76_coverage_threshold_failures_are_kept_without_ansi_codes", func(t *testing.T) {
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
		t.Run("GH-76_"+tc.name+"_errors_are_kept", func(t *testing.T) {
			d := digest.Parse("build\tcompile\t2026-12-13T10:00:00Z " + tc.line + "\n")
			if diff := cmp.Diff([]string{tc.want}, d.Jobs[0].Errors); diff != "" {
				t.Errorf("errors (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("GH-76_the_exit_code_line_and_passing_lines_are_no_errors", func(t *testing.T) {
		d := digest.Parse("t\ts\t2026-12-13T10:00:00Z ok all passed\nt\ts\t2026-12-13T10:00:00Z " +
			"##[error]Process completed with exit code 1.\n")
		if got := d.Jobs[0].Errors; len(got) != 0 {
			t.Errorf("errors = %q, want none", got)
		}
	})

	t.Run("GH-76_error_lines_are_bounded_and_distinct", func(t *testing.T) {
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

// see SCENARIOS TR-7
func TestFirstErrorSkipsNixProgress(t *testing.T) {
	nix := []string{
		"copying path '/nix/store/abc-perl5.40-Test-Fatal-0.017' from 'https://cache.nixos.org'...",
		"building '/nix/store/def-failed-tests.drv'...",
		"these 12 paths will be fetched (3.4 MiB download, 20.1 MiB unpacked):",
	}
	log := func(lines ...string) string {
		var b strings.Builder
		for _, l := range lines {
			fmt.Fprintf(&b, "Coverage\tcoverage\t2026-12-13T10:00:00.1234567Z %s\n", l)
		}
		return b.String()
	}
	cov := "check-coverage-stable: internal/sched covers 8908 statements, first only: internal/sched/merge_after.go:28.86,30.4"
	tests := []struct{ name, log, want string }{
		{"TR-7_coverage_line_before_make_error_beats_nix_fetch_lines",
			log(append(append([]string{}, nix...), cov, "make: *** [Makefile:104: coverage-stable] Error 1")...), cov},
		{"TR-7_coverage_line_before_the_error_marker",
			log(append(append([]string{}, nix...), cov, "##[error]Process completed with exit code 2.")...), cov},
		{"TR-7_a_real_fetch_failure_stays_the_first_error",
			log(nix[0], "error: unable to download 'https://cache.nixos.org/abc.narinfo': HTTP error 503",
				"make: *** [Makefile:104: coverage-stable] Error 1"),
			"error: unable to download 'https://cache.nixos.org/abc.narinfo': HTTP error 503"},
		{"TR-7_only_a_terminator_is_its_own_error",
			log(nix[0], "make: *** [Makefile:104: coverage-stable] Error 1"),
			"make: *** [Makefile:104: coverage-stable] Error 1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := digest.Parse(tc.log)
			if len(d.Jobs) != 1 {
				t.Fatalf("jobs = %d, want 1", len(d.Jobs))
			}
			if got := d.Jobs[0].FirstError; got != tc.want {
				t.Errorf("FirstError = %q, want %q", got, tc.want)
			}
		})
	}
}

// see SCENARIOS TR-8
func TestPlaywrightFailureBeforeNoise(t *testing.T) {
	const pre = "web\te2e\t2026-12-16T09:00:00Z "
	fontconfig := pre + "Fontconfig error: No writable cache directories\n"
	for name, log := range map[string]string{
		"numbered_header": fontconfig + pre + "  1) [chromium] › tests/e2e/a.spec.ts:43:5 › board › shows ──\n" +
			pre + "    Error: expect(locator).toBeVisible()\n" + pre + "    Expected: visible\n",
		"tick_line": fontconfig + pre + "  ✘  1 [chromium] › tests/e2e/a.spec.ts:43:5 › board › shows (5.0s)\n" +
			pre + "    Error: expect(locator).toBeVisible()\n" + pre + "    Expected: visible\n",
	} {
		t.Run("TR-8_"+name, func(t *testing.T) {
			d := digest.Parse(log)
			j := d.Jobs[0]
			if want := "Error: expect(locator).toBeVisible()"; j.FirstError != want {
				t.Errorf("FirstError = %q, want %q", j.FirstError, want)
			}
			if diff := cmp.Diff([]string{"tests/e2e/a.spec.ts"}, j.Files); diff != "" {
				t.Errorf("Files (-want +got):\n%s", diff)
			}
			if !strings.Contains(strings.Join(j.Assertions, "\n"), "Expected: visible") {
				t.Errorf("Assertions = %q, want the expect diff", j.Assertions)
			}
		})
	}
}
