package gate_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// clashDesc is the description the merge-time backstop posts with a failed fanin/clash.
const clashDesc = `clash with #770: number 0105 of series migrations/(\d{4})_`

// clashCheck is fanin/clash in state at minute, with the backstop's description.
func clashCheck(state forge.CheckState, minute int) forge.Check {
	c := check(gate.ClashContext, state, minute)
	c.Description = clashDesc
	return c
}

// see SCENARIOS CH-69
func TestClashRed(t *testing.T) {
	ci := check("ci", forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 5, "")
	clashRed := gate.Result{Verdict: gate.Red, Cause: gate.CauseClash, Head: headSHA,
		Reasons: []string{gate.ClashReason + clashDesc}}
	tests := []struct {
		name   string
		pr     forge.PR
		target gate.Target
		want   gate.Result
	}{
		{"CH-69_a_red_clash_alone_is_a_clash_red_not_a_CI_red", openPR(ci, clashCheck(forge.CheckFailure, 1), ready),
			githubTarget(), clashRed},
		{"CH-69_a_red_clash_needs_no_settled_CI", openPR(check("ci", forge.CheckPending, 0),
			clashCheck(forge.CheckFailure, 1), ready), githubTarget(), clashRed},
		{"CH-69_a_red_clash_next_to_a_failed_check_rides_along_as_also", openPR(check("ci", forge.CheckFailure, 0),
			clashCheck(forge.CheckFailure, 1), ready), githubTarget(),
			gate.Result{Verdict: gate.Red, Cause: gate.CauseCI, Also: []gate.Cause{gate.CauseClash},
				Reasons: []string{"failed: ci failure", gate.ClashReason + clashDesc}}},
		{"CH-69_only_the_newest_clash_status_counts", openPR(ci, clashCheck(forge.CheckFailure, 1),
			clashCheck(forge.CheckSuccess, 2), ready), githubTarget(),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"CH-69_a_clash_status_alone_is_no_CI", openPR(clashCheck(forge.CheckSuccess, 1), ready), githubTarget(),
			pendingFor(gate.WaitNoChecks)},
		{"CH-69_Gitea_a_red_clash_alone_is_a_clash_red", openPR(ci, clashCheck(forge.CheckFailure, 1)), giteaTarget(),
			gate.Result{Verdict: gate.Red, Cause: gate.CauseClash, Head: headSHA,
				Reasons: []string{gate.ClashReason + clashDesc}}},
		{"CH-69_Gitea_a_red_clash_next_to_a_failed_check_rides_along", openPR(check("ci", forge.CheckFailure, 0),
			clashCheck(forge.CheckFailure, 1)), giteaTarget(),
			gate.Result{Verdict: gate.Red, Cause: gate.CauseCI, Also: []gate.Cause{gate.CauseClash},
				Reasons: []string{"failed: ci failure", gate.ClashReason + clashDesc}}},
		{"CH-69_Gitea_a_clash_status_alone_is_no_status", openPR(clashCheck(forge.CheckSuccess, 1)), giteaTarget(),
			pendingFor(gate.WaitNoChecks)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got gate.Result
			if tt.target.Kind == forge.KindGitHub {
				got = gate.GitHub(tt.pr, tt.target)
			} else {
				got = gate.Gitea(tt.pr, tt.target)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("verdict (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS CH-69
func TestMirrorKeepsClash(t *testing.T) {
	t.Run("CH-69_a_mirror_gate_keeps_a_red_clash", func(t *testing.T) {
		m := &fakeMirror{res: gate.MirrorResult{Passed: true}}
		got := mustRead(t, answer(mirrorPR(clashCheck(forge.CheckFailure, 2))), mirrorTarget(m))
		if got.Verdict != gate.Red || got.Cause != gate.CauseClash {
			t.Errorf("Read = %+v, want RED with cause %s", got, gate.CauseClash)
		}
	})
}
