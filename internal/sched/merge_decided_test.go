package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// autoRig is a line of two PRs that need no go: merge.policy is go and every file matches merge.auto_paths. #42 has the
// turn and catches up, #43 holds the base and waits behind it.
func autoRig(t *testing.T) (*mergeRig, *lineBase) {
	t.Helper()
	r, b, runs := lineRig(t, 2, 1, func(p *config.Project) {
		p.Merge.Policy, p.Merge.AutoPaths = config.MergePolicyGo, []string{docsGlob}
	})
	b.holds(head43)
	r.changes("docs/a.md")
	r.green(runs...)
	r.wantUpdates(b, "#42@h42")
	return r, b
}

// holds marks head as one that contains the base.
func (b *lineBase) holds(head string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.has[head] = b.pre
}

// changes sets the files every PR changes.
func (r *mergeRig) changes(files ...string) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.f.files = files
}

// pushed gives #43 a green head that holds the base and changes a file outside merge.auto_paths.
func (r *mergeRig) pushed(b *lineBase) {
	b.holds("pushed")
	r.changes("docs/a.md", codeFile)
	r.f.answerFor(linePR(43, "pushed", forge.CheckSuccess))
}

// holdMerges opens a merge hold on every PR and returns its id.
func (r *mergeRig) holdMerges() (id string) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) (err error) {
		id, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: lineHold})
		return err
	})
	r.settled()
	return id
}

// strict is the rig's config without merge.auto_paths.
func (r *mergeRig) strict() config.Config {
	cfg := r.cfg
	cfg.Projects = append([]config.Project(nil), cfg.Projects...)
	cfg.Projects[0].Merge.AutoPaths = nil
	return cfg
}

// asksForGo waits until a2 is ready for the owner's go and checks that nothing merged and a2 kept its place in line.
func (r *mergeRig) asksForGo() {
	r.t.Helper()
	r.until(func() bool {
		vs := r.events("a2", model.EventGateVerdict)
		return len(vs) > 1 && strings.Contains(vs[len(vs)-1], GoPolicyNote) || strings.Contains(strings.Join(r.log.all(), ","), "merge #")
	})
	r.noBackground()
	r.wantMerges()
	turns, err := r.st.MergeTurns(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, m := range turns {
		if m.TaskID == "a2" && m.Position == 2 {
			return
		}
	}
	r.t.Errorf("merge line = %+v, want a2 still at position 2", turns)
}

// see SCENARIOS MG-50
func TestWaitingMergeDecidedAnew(t *testing.T) {
	parallel(t)
	passOn := func(r *mergeRig) { r.ci("a1", 42, forge.CheckFailure) }
	for name, change := range map[string]func(*mergeRig, *lineBase){
		"MG-50_a_head_pushed_outside_the_auto_paths": func(r *mergeRig, b *lineBase) { r.pushed(b) },
		"MG-50_a_reload_that_removes_the_auto_paths": func(r *mergeRig, _ *lineBase) {
			if err := r.reconfigure(r.strict()); err != nil {
				r.t.Fatal(err)
			}
		},
		"MG-50_a_pushed_head_and_a_restart": func(r *mergeRig, b *lineBase) {
			r.pushed(b)
			r.restart()
		},
		"MG-50_a_restart_with_the_auto_paths_removed": func(r *mergeRig, _ *lineBase) {
			r.cfg = r.strict()
			r.restart()
		},
	} {
		t.Run(name+"_asks_for_the_go_when_the_turn_passes_on", func(t *testing.T) {
			r, b := autoRig(t)
			change(r, b)
			passOn(r)
			r.asksForGo()
		})
	}
	t.Run("MG-50_a_head_pushed_while_waiting_asks_for_the_go_after_the_turn_limit", func(t *testing.T) {
		r, b := autoRig(t)
		r.pushed(b)
		r.advance(MergeTurnLimit)
		r.asksForGo()
	})
	for name, change := range map[string]func(*mergeRig, *lineBase){
		"MG-50_a_head_pushed_during_a_hold": func(r *mergeRig, b *lineBase) { r.pushed(b) },
		"MG-50_a_reload_during_a_hold": func(r *mergeRig, _ *lineBase) {
			if err := r.reconfigure(r.strict()); err != nil {
				r.t.Fatal(err)
			}
		},
	} {
		t.Run(name+"_asks_for_the_go_after_the_lift", func(t *testing.T) {
			r, b := autoRig(t)
			id := r.holdMerges()
			passOn(r)
			change(r, b)
			r.lift(id)
			r.asksForGo()
		})
	}
	t.Run("MG-50_a_reload_ends_the_go_and_asks_again", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 0, func(p *config.Project) { p.Merge.Policy = config.MergePolicyGo })
		r.green(runs...)
		b.grow()
		b.holds(head43)
		r.goMerge("a1")
		r.goMerge("a2")
		r.quiet()
		r.wantUpdates(b, "#42@h42")
		cfg := r.strict()
		cfg.Projects[0].Merge.MovedRounds++
		if err := r.reconfigure(cfg); err != nil {
			t.Fatal(err)
		}
		passOn(r)
		r.asksForGo()
		if got := len(r.events("a2", model.EventGoEnded)); got != 1 {
			t.Errorf("go_ended of a2 = %d, want 1", got)
		}
	})
	t.Run("MG-50_an_unchanged_PR_merges_straight_away", func(t *testing.T) {
		r, b := autoRig(t)
		r.restart()
		passOn(r)
		r.until(r.taskIn("a2", model.TaskDone))
		r.wantUpdates(b, "#42@h42")
		r.wantMerges(merged43)
	})
}

// leftover arms a gate timer of a2 while its merge waits and fires it, so the gate reads the present head.
func (r *mergeRig) leftover() {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "a2", Kind: gate.TimerRetry,
			DueAt: r.clk.Now().Add(time.Second)})
		return err
	})
	calls := func() int {
		r.f.mu.Lock()
		defer r.f.mu.Unlock()
		return r.f.calls
	}
	reads := calls()
	r.advance(time.Second)
	r.noBackground()
	if calls() == reads {
		r.t.Fatal("the leftover gate timer read no PR")
	}
}

// approved is what the merge line of a2 was approved with.
func (r *mergeRig) approved() model.MergeApproval {
	r.t.Helper()
	turns, err := r.st.MergeTurns(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, m := range turns {
		if m.TaskID == "a2" {
			return m.Approved
		}
	}
	r.t.Fatalf("a2 is not in line: %+v", turns)
	return model.MergeApproval{}
}

// see SCENARIOS MG-50: a gate read while the PR waits changes nothing of what was approved.
func TestWaitingMergeApprovalKept(t *testing.T) {
	r, b := autoRig(t)
	before := r.approved()
	if before.Head != head43 || before.Go || before.Config == "" {
		t.Errorf("approval = %+v, want h43 without a go and with its config", before)
	}
	r.pushed(b)
	r.leftover()
	if diff := cmp.Diff(before, r.approved()); diff != "" {
		t.Errorf("approval after the read of a new head (-want +got):\n%s", diff)
	}
	r.onLoop(func(context.Context) {
		if got := r.s.readyHead["a2"]; got != head43 {
			t.Errorf("ready head = %q, want h43: merge.auto_paths does not allow the new one", got)
		}
	})
	r.ci("a1", 42, forge.CheckFailure)
	r.asksForGo()
}

// see SCENARIOS MG-50: a head the go question names is no ready head before the go, also after a restart.
func TestAskedHeadIsNotReady(t *testing.T) {
	r, _, runs := lineRig(t, 1, 0, func(p *config.Project) { p.Merge.Policy = config.MergePolicyGo })
	r.green(runs...)
	ready := func() (head string) {
		r.onLoop(func(context.Context) { head = r.s.readyHead["a1"] })
		return head
	}
	waits := func(when string) {
		t.Helper()
		if got := ready(); got != "" {
			t.Errorf("ready head %s = %q, want none before the go", when, got)
		}
		if got := storedPhase(t, r.st, "a1"); got != model.PhaseWaitingGo {
			t.Errorf("phase %s = %s, want %s", when, got, model.PhaseWaitingGo)
		}
	}
	waits("with the question put")
	r.restart()
	r.quiet()
	waits("after a restart")
	r.wantMerges()
	r.goMerge("a1")
	r.until(r.taskIn("a1", model.TaskDone))
	r.wantMerges("merge #42")
}

// see SCENARIOS MG-50: the owner's go on an analysis PR is for one head, whatever the CI of a later one says.
func TestWaitingAnalysisGo(t *testing.T) {
	parallel(t)
	rig := func(t *testing.T) (*mergeRig, *lineBase) {
		r, b, runs := ownedLineRig(t, 1, 1, func(r *mergeRig) { r.withOwner() })
		b.holds(head43)
		r.f.answerFor(linePR(43, head43, forge.CheckSuccess))
		run := r.startAnalysis("a2")
		r.green(runs...)
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 43})
		r.until(func() bool { return len(r.events("a2", model.EventGateVerdict)) == 1 })
		r.goMerge("a2")
		r.settled()
		r.wantUpdates(b, "#42@h42")
		if got := r.approved(); got.Head != head43 || !got.Go {
			t.Errorf("approval = %+v, want a go for h43", got)
		}
		return r, b
	}
	push := func(r *mergeRig, b *lineBase, ci forge.CheckState) {
		b.holds("pushed")
		r.f.answerFor(linePR(43, "pushed", ci))
	}
	asked := func(r *mergeRig, want int) {
		r.t.Helper()
		r.noBackground()
		r.until(func() bool {
			return len(r.events("a2", model.EventGateVerdict)) >= want || slices.Contains(r.log.all(), merged43)
		})
		r.noBackground()
		r.wantMerges()
		if got := len(r.events("a2", model.EventGoEnded)); got != 1 {
			r.t.Errorf("go_ended = %d, want 1", got)
		}
	}
	for _, ci := range []forge.CheckState{forge.CheckPending, forge.CheckSuccess} {
		t.Run(fmt.Sprintf("MG-50_a_head_pushed_with_CI_%s_at_the_turn_asks_again", ci), func(t *testing.T) {
			r, b := rig(t)
			push(r, b, ci)
			r.ci("a1", 42, forge.CheckFailure)
			r.noBackground()
			if ci != forge.CheckSuccess {
				r.ci("a2", 43, forge.CheckSuccess)
			}
			asked(r, 2)
		})
	}
	t.Run("MG-50_a_head_pushed_with_red_CI_at_the_turn_asks_again_once_it_is_green", func(t *testing.T) {
		r, b := rig(t)
		push(r, b, forge.CheckFailure)
		r.ci("a1", 42, forge.CheckFailure)
		r.until(r.taskIn("a2", model.TaskNeedsOwner))
		r.f.answerFor(linePR(43, "pushed2", forge.CheckSuccess))
		b.holds("pushed2")
		r.retryGateOf("a2")
		asked(r, 2)
	})
	t.Run("MG-50_a_head_pushed_after_a_pending_read_at_the_turn_asks_again", func(t *testing.T) {
		r, b := rig(t)
		r.f.answerFor(linePR(43, head43, forge.CheckPending))
		r.ci("a1", 42, forge.CheckFailure)
		r.noBackground()
		push(r, b, forge.CheckPending)
		r.ci("a2", 43, forge.CheckSuccess)
		asked(r, 2)
	})
	t.Run("MG-50_an_unchanged_head_merges_on_the_go", func(t *testing.T) {
		r, _ := rig(t)
		r.ci("a1", 42, forge.CheckFailure)
		r.until(r.taskIn("a2", model.TaskDone))
		r.wantMerges(merged43)
	})
}
