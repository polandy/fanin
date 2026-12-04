package gate_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// see SCENARIOS GH-26
func TestRequiredCheckNeverRan(t *testing.T) {
	codeql := check("CodeQL", forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 1, "")
	t.Run("GH-26_a_required_check_absent_on_the_head_is_pending_never_green", func(t *testing.T) {
		got := mustRead(t, answer(openPR(codeql, ready)), at(githubTarget(), 2, ciCheck, "render"))
		want := requiredFor(ciCheck, "render")
		want.Head = headSHA
		got.Pending = nil
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-26_absent_past_required_wait_is_the_named_hold", func(t *testing.T) {
		tg := githubTarget()
		tg.Required = []string{ciCheck, "render"}
		step, armed := drive(t, answer(openPR(codeql, ready)), limits(), tg)
		want := redFor(gate.CauseUnposted, "required checks ci, render never started on "+headSHA)
		want.Head = headSHA
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
		if last := armed[len(armed)-1].DueAt.Sub(start); last > 16*time.Minute {
			t.Errorf("held until %s, want the 15m required_wait", last)
		}
	})
	t.Run("GH-26_one_absent_check_is_named_singular", func(t *testing.T) {
		tg := githubTarget()
		tg.Required = []string{ciCheck}
		step, _ := drive(t, answer(openPR(codeql, ready)), limits(), tg)
		want := redFor(gate.CauseUnposted, "required check ci never started on "+headSHA)
		want.Head = headSHA
		if diff := cmp.Diff(want, step.Result); diff != "" {
			t.Errorf("final (-want +got):\n%s", diff)
		}
	})
}
