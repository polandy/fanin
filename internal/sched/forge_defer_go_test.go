package sched

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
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
func TestForgeDeferOwedMergeNeedsItsGo(t *testing.T) {
	t.Run("GH-107_a_new_head_ends_an_owed_resumed_merge_with_its_go", func(t *testing.T) {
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
	})

	t.Run("GH-107_a_resumed_merge_without_a_go_head_is_refused_under_policy_go", func(t *testing.T) {
		r, _ := cutMerge(t)
		loops, err := r.st.LoopStates(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range loops {
			l.GoHead, l.ReadyHead = "", ""
			r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetLoopState(ctx, l) })
		}
		r.restartWith(func(*fakeRuntime) {})
		r.until(func() bool {
			return len(r.events("a1", model.EventGateVerdict)) > 1 || r.task("a1").State == model.TaskDone
		})
		r.noBackground()
		if diff := cmp.Diff([]string{merged42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS GH-107
func TestForgeDeferEveryGoEndDropsTheOwedMerge(t *testing.T) {
	const given = "0ld"
	for name, end := range map[string]func(t *testing.T, r *siteRig) error{
		"end_go": func(t *testing.T, r *siteRig) error {
			return r.s.endGo(t.Context(), r.p, r.run, movedHead, draftGo)
		},
		"carry_go": func(t *testing.T, r *siteRig) error {
			return r.s.carryGo(t.Context(), r.p, r.run, given, movedHead)
		},
		"another_ready_head": func(_ *testing.T, r *siteRig) error {
			r.s.bindReady(deferredTask, movedHead)
			return nil
		},
		"ungiven_go": func(t *testing.T, r *siteRig) error {
			r.h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha,
					TaskID: deferredTask, RunID: r.run.ID})
				return err
			})
			return r.s.dropUngivenGo(t.Context(), deferredTask, movedHead)
		},
		"forgotten_go": func(_ *testing.T, r *siteRig) error {
			r.s.forgetGo(deferredTask)
			return nil
		},
	} {
		t.Run("GH-107_no_go_no_owed_merge/"+name, func(t *testing.T) {
			r := newSiteRig(t, model.TaskGating, model.RunReported, donePR)
			r.s.goHead[deferredTask], r.s.goAgain[deferredTask] = given, true
			r.s.resumeOwed[deferredTask] = mergeJob{p: r.p, run: r.run, pr: heldPR, resume: resumeMerge}
			if err := end(t, r); err != nil {
				t.Fatal(err)
			}
			if r.s.merging(deferredTask) {
				t.Error("the merge is still owed")
			}
		})
	}
}

// see SCENARIOS GH-107
func TestForgeDeferOwedMergeTakesTheReloadedPolicy(t *testing.T) {
	for name, after := range map[string]forge.PR{"same_head": greenPR(), "moved_head": movedPR()} {
		t.Run("GH-107_a_reload_to_policy_go_during_the_wait_merges_nothing/"+name, func(t *testing.T) {
			r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, codeFile)
			gates := &fakeGates{forge: r.f}
			r.gates = gates
			m := &blockingMerger{log: r.log, f: r.f, after: after, in: make(chan struct{}, 1)}
			r.merger = m
			r.start()
			r.readyPR()
			r.await(m.in)
			r.stop()
			gates.err = limited(resetIn)
			r.restartWith(func(*fakeRuntime) {})
			r.until(r.hasEvent("a1", model.EventForgeRateLimited))
			r.noBackground()
			r.onLoop(func(context.Context) { gates.err = nil })
			cfg := mergeConfig()
			cfg.Projects[0].Merge.Policy = config.MergePolicyGo
			if err := r.reconfigure(cfg); err != nil {
				t.Fatal(err)
			}
			verdicts := len(r.events("a1", model.EventGateVerdict))
			r.advance(resetIn + gate.RateLimitMargin)
			r.until(func() bool {
				return len(r.events("a1", model.EventGateVerdict)) > verdicts || r.task("a1").State == model.TaskDone
			})
			r.noBackground()
			if diff := cmp.Diff([]string{merged42}, r.log.all()); diff != "" {
				t.Errorf("merges (-want +got):\n%s", diff)
			}
			if got := r.task("a1").State; got == model.TaskDone {
				t.Errorf("task state = %s, want it to wait for a go", got)
			}
		})
	}
}
