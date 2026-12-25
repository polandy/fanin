package sched

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// cutMerge stops fanind while the go merge of a1 is in flight; the PR then answers a green head nobody gave a go for.
func cutMerge(t *testing.T) (*mergeRig, *fakeGates) {
	t.Helper()
	r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub)
	gates := &fakeGates{forge: r.f}
	r.gates = gates
	m := &blockingMerger{log: r.log, f: r.f, after: movedPR(), in: make(chan struct{}, 1)}
	r.merger = m
	r.start()
	r.readyPR()
	r.goMerge("a1")
	r.await(m.in)
	r.stop()
	return r, gates
}

// see SCENARIOS GH-107
func TestForgeDeferLimitedResumeKeepsNoGoForAnotherHead(t *testing.T) {
	r, gates := cutMerge(t)
	gates.once = limited(-resetIn)
	r.restartWith(func(*fakeRuntime) {})
	r.until(r.hasEvent("a1", model.EventGoEnded))
	r.noBackground()
	r.stop()
	r.restartWith(func(*fakeRuntime) {})
	r.noBackground()
	if diff := cmp.Diff([]string{merged42}, r.log.all()); diff != "" {
		t.Errorf("merges (-want +got):\n%s", diff)
	}
	if got := r.task("a1").State; got == model.TaskDone {
		t.Errorf("task state = %s, want the new head to wait for a go", got)
	}
}

// waitChange is what happens to a task while its cut-off merge waits for the reset.
type waitChange struct {
	name string
	// goGiven starts the merge by the owner's go under merge.policy go, not by itself.
	goGiven bool
	start   func(*config.Project)
	reload  func(*config.Project)
	pr      *forge.PR
	stop    bool // a stop hold on the project
	// merged is the head the gate turn after the reset merges, "" for none.
	merged string
}

func waitChanges() []waitChange {
	red, draft, moved := redPR(), draftPR(), movedPR()
	return []waitChange{
		{name: "nothing", merged: greenPR().HeadSHA},
		{name: "release_branches", reload: func(p *config.Project) { p.Merge.ReleaseBranches = []string{"*", "*/*"} }},
		{name: "oc_merge_manual",
			start:  func(p *config.Project) { p.WorkerKind, p.OCMerge = intake.KindOpencode, config.OCMergeAuto },
			reload: func(p *config.Project) { p.WorkerKind, p.OCMerge = intake.KindOpencode, config.OCMergeManual }},
		{name: "policy_go", reload: func(p *config.Project) { p.Merge.Policy = config.MergePolicyGo }},
		{name: "go_withdrawn", goGiven: true, pr: &draft},
		{name: "red_ci", pr: &red},
		{name: "new_head_after_a_go", goGiven: true, pr: &moved},
		{name: "new_head_under_auto", pr: &moved, merged: movedHead},
		{name: "project_stopped", stop: true},
	}
}

// see SCENARIOS GH-107, WD-9
func TestForgeDeferLimitedMergeIsGatedAnew(t *testing.T) {
	for _, tc := range waitChanges() {
		for _, restart := range []bool{false, true} {
			name := "GH-107_after_the_wait_only_a_new_verdict_merges/" + tc.name
			if restart {
				name += "_over_a_restart"
			}
			t.Run(name, func(t *testing.T) { limitedMerge(t, tc, restart) })
		}
	}
}

// limitedMerge expires the lease of a stuck merge, limits the read of its retry, applies tc during the wait and
// checks what the reset merges.
func limitedMerge(t *testing.T, tc waitChange, restart bool) {
	cfg := mergeRetryConfig()
	cfg.Projects[0].Merge.Policy = config.MergePolicyAuto
	if tc.goGiven {
		cfg.Projects[0].Merge.Policy = config.MergePolicyGo
	}
	if tc.start != nil {
		tc.start(&cfg.Projects[0])
	}
	r := prRig(t, cfg)
	r.f.files = []string{codeFile}
	gates := &fakeGates{forge: r.f, kind: forge.KindGitHub}
	r.gates = gates
	in := stuckMerge(t, r, 1, false)
	r.start()
	r.readyPR()
	if tc.goGiven {
		r.goMerge("a1")
	}
	r.await(in)
	r.expire(model.LeaseMerge)
	r.until(func() bool { return len(r.retries("a1")) == 1 })
	var reset time.Time
	r.onLoop(func(context.Context) {
		reset = r.clk.Now().Add(RetryBackoff + resetIn)
		gates.err = &forge.RateLimitedError{Until: reset, Detail: "limit"}
	})
	r.advance(RetryBackoff)
	r.until(func() bool { return r.timers("a1")[gate.TimerRetry].Equal(reset.Add(gate.RateLimitMargin)) })
	r.noBackground()
	if r.loopOf("a1").Merging {
		t.Error("the stored loop state still merges during the wait, want no merge kept")
	}
	if restart {
		r.stop()
	}
	if tc.pr != nil {
		r.f.answer(*tc.pr)
	}
	if tc.stop {
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldStop, Reason: "stopped"})
			return err
		})
	}
	change := func(p *config.Project) {
		gates.err = nil
		if tc.reload != nil {
			tc.reload(p)
		}
	}
	if restart {
		change(&cfg.Projects[0])
		r.restartWith(func(*fakeRuntime) {})
		r.noBackground()
	} else {
		r.onLoop(func(context.Context) { change(&r.s.projects[0]) })
	}
	verdicts := len(r.events("a1", model.EventGateVerdict))
	r.advance(reset.Add(gate.RateLimitMargin).Sub(r.clk.Now()))
	r.until(func() bool {
		if tc.merged != "" {
			return r.task("a1").State == model.TaskDone
		}
		return r.logged(GateWaits)() || len(r.events("a1", model.EventGateVerdict)) > verdicts ||
			r.task("a1").State == model.TaskDone
	})
	r.noBackground()
	heads := r.m.boundHeads()
	if tc.merged == "" {
		if len(heads) != 1 {
			t.Errorf("merge calls = %v, want only the stuck one", heads)
		}
		if got := r.task("a1").State; got == model.TaskDone {
			t.Errorf("task state = %s, want the change to hold it", got)
		}
		return
	}
	if len(heads) != 2 || heads[1] != tc.merged {
		t.Errorf("merge calls = %v, want a second one of %s", heads, tc.merged)
	}
	if len(r.events("a1", model.EventGateVerdict)) <= verdicts {
		t.Error("merged without a new gate verdict")
	}
}

// see SCENARIOS GH-107, PH-8
func TestForgeDeferMergedPRStillRunsTheHook(t *testing.T) {
	t.Run("GH-107_a_cut_off_merge_of_an_analysis_task_found_merged_runs_the_hook", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		gates := &fakeGates{forge: r.f}
		r.gates = gates
		m := &blockingMerger{log: r.log, f: r.f, after: mergedPR(), in: make(chan struct{}, 1)}
		r.merger = m
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(m.in)
		r.stop()
		gates.err = limited(resetIn)
		r.restartWith(func(*fakeRuntime) {})
		r.until(func() bool { return r.timers("a1")[gate.TimerRetry].Equal(resetDue) })
		r.noBackground()
		gates.err = nil
		r.advance(resetDue.Sub(r.clk.Now()))
		r.until(func() bool { return r.task("a1").State != model.TaskGating })
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
}
