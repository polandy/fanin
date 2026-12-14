package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/digest"
)

func TestOwnCodeFailure(t *testing.T) {
	scope := []string{"internal/gate/**"}
	fail := func(files ...string) digest.Job {
		return digest.Job{Kind: digest.KindFail, Tests: []string{"TestX"}, Files: files}
	}
	for _, tc := range []struct {
		name  string
		d     digest.Digest
		paths []string
		want  bool
	}{
		{"GH-53_a_test_file_in_scope_by_module_path_is_own", digest.Digest{Jobs: []digest.Job{
			fail("github.com/polandy/fanin/internal/gate/gate_test.go")}}, scope, true},
		{"GH-53_a_task_without_a_scope_owns_every_test", digest.Digest{Jobs: []digest.Job{fail("x_test.go")}}, nil, true},
		{"GH-53_a_test_file_outside_the_scope_is_not_own", digest.Digest{Jobs: []digest.Job{
			fail("internal/sched/sched_test.go")}}, scope, false},
		{"GH-53_a_timeout_is_not_own", digest.Digest{Jobs: []digest.Job{{Kind: digest.KindTimeout,
			Tests: []string{"TestX"}, Files: []string{"internal/gate/gate_test.go"}}}}, scope, false},
		{"GH-53_a_job_without_test_names_is_not_own", digest.Digest{Jobs: []digest.Job{{Kind: digest.KindFail}}},
			scope, false},
		{"GH-53_an_unreadable_log_is_not_own", digest.Digest{Unreadable: "HTTP 502"}, scope, false},
		{"GH-77_lint_findings_in_scope_are_own", digest.Digest{Jobs: []digest.Job{{Kind: digest.KindFail,
			Findings: []string{"internal/gate/a.go:3:1: SA4006 unused"}}}}, scope, true},
		{"GH-77_lint_findings_outside_the_scope_are_not_own", digest.Digest{Jobs: []digest.Job{{Kind: digest.KindFail,
			Findings: []string{"internal/sched/a.go:3:1: SA4006 unused"}}}}, scope, false},
		{"GH-77_a_failure_without_tests_or_findings_is_not_own", digest.Digest{Jobs: []digest.Job{{Kind: digest.KindFail,
			Errors: []string{"boom"}}}}, scope, false},
		{"GH-53_no_failed_job_is_not_own", digest.Digest{}, scope, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ownCodeFailure(tc.d, tc.paths); got != tc.want {
				t.Errorf("ownCodeFailure = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRedStep(t *testing.T) {
	d := digest.Digest{Jobs: []digest.Job{{Name: "ci", Step: "vet", FirstError: "SA4006 unused"}}}
	if got, want := redStep(d), "ci / vet: SA4006 unused"; got != want {
		t.Errorf("GH-77 redStep = %q, want %q", got, want)
	}
	if got := redStep(digest.Digest{}); got != "" {
		t.Errorf("GH-77 redStep of an empty digest = %q", got)
	}
}
