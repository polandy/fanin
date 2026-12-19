package sched

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

func TestMovedRounds(t *testing.T) {
	t.Run("MG-36_a_head_that_keeps_moving_gates_each_new_head_and_then_asks_the_owner", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, codeFile)
		r.m.err = fmt.Errorf("%w: expected head sha didn't match current head ref (HTTP 422)", forge.ErrHeadMoved)
		r.m.during = func() { r.f.answer(movedPR()) }
		r.start()
		r.readyPR()
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		want := []string{greenPR().HeadSHA, movedHead, movedHead}
		if diff := cmp.Diff(want, r.m.boundHeads()); diff != "" {
			t.Errorf("merge calls (-want +got):\n%s", diff)
		}
		if got := len(r.events("a1", model.EventGateVerdict)); got != 3 {
			t.Errorf("gate verdicts = %d, want one for each of the 3 rounds", got)
		}
		if got := r.lastDetail("a1"); !strings.Contains(got, "moved in 3 consecutive") {
			t.Errorf("task detail = %q, want the moved-head question", got)
		}
		if got := r.m.unbound; len(got) != 0 {
			t.Errorf("merges on a stale verdict = %q, want none", got)
		}
	})
}
