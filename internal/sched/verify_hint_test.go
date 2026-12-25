package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS VF-61: the hint of a failed verify, every branch, without a loop whose timing decides which run.
func TestVF61VerifyHint(t *testing.T) {
	parallel(t)
	const (
		task = model.TaskID("a1")
		why  = "fanin/verify failed"
	)
	outcome := func(reasons []string, evidence string) *VerifyOutcome {
		return &VerifyOutcome{Head: headFirst, Reasons: reasons, Evidence: evidence}
	}
	reasons := []string{testVerifyFailMsg, "the page stays blank"}
	const findings = why + "; findings: " + testVerifyFailMsg + "; the page stays blank"
	for _, tc := range []struct {
		name string
		host string
		out  *VerifyOutcome
		want string
	}{
		{"VF-61_no_outcome_leaves_the_gate_reason", config.HostLocal, nil, why},
		{"VF-61_an_outcome_of_another_head_leaves_the_gate_reason", config.HostLocal,
			&VerifyOutcome{Head: headPushed, Reasons: reasons, Evidence: testVerifyEvDir}, why},
		{"VF-61_no_reasons_and_no_evidence", config.HostLocal, outcome(nil, ""), why},
		{"VF-61_reasons_without_evidence", config.HostLocal, outcome(reasons, ""), findings},
		{"VF-61_reasons_and_evidence_here", config.HostLocal, outcome(reasons, testVerifyEvDir),
			findings + "; evidence: " + testVerifyEvDir},
		{"VF-61_evidence_of_a_project_without_a_host_is_here", "", outcome(nil, testVerifyEvDir),
			why + "; evidence: " + testVerifyEvDir},
		{"VF-61_reasons_and_evidence_on_the_control_host", hostFar, outcome(reasons, testVerifyEvDir),
			findings + "; evidence on the control host: " + testVerifyEvDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Scheduler{verifyOut: map[model.TaskID]VerifyOutcome{}}
			if tc.out != nil {
				s.verifyOut[task] = *tc.out
			}
			got := s.verifyHint(config.Project{Host: tc.host}, task, gate.Result{Head: headFirst}, why)
			if got != tc.want {
				t.Errorf("verifyHint = %q, want %q", got, tc.want)
			}
		})
	}
}
