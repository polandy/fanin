package sched

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// cmpIgnoreAt skips GateVerdict.At; verdicts checks it against the event time.
var cmpIgnoreAt = cmp.FilterPath(func(p cmp.Path) bool { return p.Last().String() == ".At" }, cmp.Ignore())

// verdicts are the structured gate verdicts of task id; each is stamped with its event's time.
func (h *harness) verdicts(id model.TaskID) []model.GateVerdict {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []model.GateVerdict
	for _, ev := range evs {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		if len(ev.Detail) == 0 || ev.Detail[0] != '{' {
			h.t.Fatalf("gate verdict %q is not the structured record", ev.Detail)
		}
		v, err := model.ParseGateVerdict(ev.Detail, ev.At)
		if err != nil {
			h.t.Fatalf("gate verdict %q: %v", ev.Detail, err)
		}
		if !v.At.Equal(ev.At) {
			h.t.Errorf("verdict at %v, want the event time %v", v.At, ev.At)
		}
		out = append(out, v)
	}
	return out
}

// TestGateVerdictRecord covers the structured detail sched writes (see SCENARIOS UI-11).
func TestGateVerdictRecord(t *testing.T) {
	t.Run("UI-11_a_green_GitHub_analysis_PR_records_gate_head_reviewer_and_repo", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.gates = &fakeGates{forge: &fakeForge{prs: []forge.PR{greenPR()}, files: []string{codeFile}}}
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.until(h.hasEvent("a1", model.EventGateVerdict))
		got := h.verdicts("a1")
		want := []model.GateVerdict{{Gate: string(forge.KindGitHub), State: model.VerdictGreen, Ready: true,
			PR: prNumber, Repo: repoAlpha, Head: "abc123", Summary: "GREEN " + prTitle + "; " + GateCodeNote,
			Reviewer: gate.ReviewContext}}
		if diff := cmp.Diff(want, got, cmpIgnoreAt); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		h.quiet()
	})

	t.Run("UI-11_an_auto_green_PR_records_a_verdict_that_is_not_ready", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		got := r.verdicts("a1")
		want := []model.GateVerdict{{Gate: string(forge.KindGitHub), State: model.VerdictGreen, PR: prNumber,
			Repo: repoAlpha, Head: "abc123", Summary: "GREEN " + prTitle + " (" + AutoNote + ")",
			Reviewer: gate.ReviewContext}}
		if diff := cmp.Diff(want, got, cmpIgnoreAt); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		r.until(r.stopped(run.Worker.Agent))
	})

	t.Run("UI-11_no_gate_seam_records_a_pending_verdict_of_no_gate", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.until(h.hasEvent("a1", model.EventGateVerdict))
		want := []model.GateVerdict{{Gate: model.GateNone, State: model.VerdictPending, Ready: true, PR: prNumber,
			Summary: GateUnreadNote}}
		if diff := cmp.Diff(want, h.verdicts("a1"), cmpIgnoreAt); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
	})
}
