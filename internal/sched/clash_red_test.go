package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// clashStatus is the fanin/clash description the merge-time backstop posts for a migration number clash.
const clashStatus = `clash with #770: number 0105 of series migrations/(\d{4})_`

// clashRedPR is a PR at head whose only red status is fanin/clash: CI and review passed.
func clashRedPR(head string) forge.PR {
	pr := headed(greenPR(), head)
	pr.Checks = append(pr.Checks, forge.Check{Name: gate.ClashContext, State: forge.CheckFailure,
		Description: clashStatus, UpdatedAt: epoch.Add(2 * time.Minute)})
	return pr
}

// logAsks are the PRs whose failed CI log f was asked for.
func (f *fakeFailLog) logAsks() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.asks...)
}

// lastNudge is the name of the newest worker_nudged event of id.
func (r *mergeRig) lastNudge(id model.TaskID) string {
	r.t.Helper()
	got := r.events(id, model.EventWorkerNudged)
	if len(got) == 0 {
		return ""
	}
	return got[len(got)-1]
}

// see SCENARIOS CH-70
func TestClashRedFixRound(t *testing.T) {
	parallel(t)
	t.Run("CH-70_a_red_clash_hands_the_worker_the_clash_and_reads_no_CI_log", func(t *testing.T) {
		r := prRig(t, mergeConfig(), clashRedPR("h1"))
		fl := &fakeFailLog{log: "build\tgo test\tFAIL x\n"}
		r.failLog = fl
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		for _, want := range []string{"#770", "0105", `migrations/(\d{4})_`, "yields", "next free number"} {
			if !strings.Contains(text, want) {
				t.Errorf("nudge = %q, want %q", text, want)
			}
		}
		if got := r.lastNudge("a1"); got != string(prompt.NudgeClash) {
			t.Errorf("last nudge = %q, want %s", got, prompt.NudgeClash)
		}
		if got := fl.logAsks(); len(got) != 0 {
			t.Errorf("failed log reads = %v, want none for a clash red", got)
		}
		if got := r.run(run.ID).Budget.FixRounds; got != 0 {
			t.Errorf("fix rounds = %d, want 0: a clash is no CI fix round", got)
		}

		r.f.answer(headed(greenPR(), "h2"))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := fl.logAsks(); len(got) != 0 {
			t.Errorf("failed log reads = %v, want none after the renumbered push", got)
		}
	})

	t.Run("CH-70_a_clash_the_worker_cannot_resolve_goes_to_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig(), clashRedPR("h1"))
		fl := &fakeFailLog{}
		r.failLog = fl
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		for i := 1; i <= ClashNudges; i++ {
			r.redRound(run, i)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		q := r.stuckQuestion("a1")
		for _, want := range []string{ClashUnresolved, "#770"} {
			if !strings.Contains(q.Question, want) {
				t.Errorf("question = %q, want %q", q.Question, want)
			}
		}
		if got := fl.logAsks(); len(got) != 0 {
			t.Errorf("failed log reads = %v, want none for a clash red", got)
		}
	})
}

// see SCENARIOS CH-70
func TestClashRedNote(t *testing.T) {
	t.Run("CH-70_a_clash_red_without_its_reason_still_names_the_rule", func(t *testing.T) {
		got := clashRedNote(gate.Result{Reasons: []string{"odd"}})
		if !strings.HasPrefix(got, "odd; ") || !strings.Contains(got, "yields") {
			t.Errorf("note = %q, want the reasons and the yield rule", got)
		}
	})
}

// see SCENARIOS CH-70
func TestClashRedReason(t *testing.T) {
	got, err := gateReason(gate.CauseClash)
	if err != nil || got != model.ReasonConflict {
		t.Errorf("gateReason(clash) = %q, %v, want %q", got, err, model.ReasonConflict)
	}
}
