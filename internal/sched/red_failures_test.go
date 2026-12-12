package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/digest"
)

func TestOwnTestFailure(t *testing.T) {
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
		{"GH-53_no_failed_job_is_not_own", digest.Digest{}, scope, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ownTestFailure(tc.d, tc.paths); got != tc.want {
				t.Errorf("ownTestFailure = %v, want %v", got, tc.want)
			}
		})
	}
}
