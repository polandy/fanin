package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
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
	b.holds("h43")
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
	t.Run("MG-50_a_go_for_the_head_stands_through_a_reload_after_one_more_gate_turn", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 0, func(p *config.Project) { p.Merge.Policy = config.MergePolicyGo })
		r.green(runs...)
		b.grow()
		b.holds("h43")
		r.goMerge("a1")
		r.goMerge("a2")
		r.quiet()
		r.wantUpdates(b, "#42@h42")
		cfg := r.strict()
		cfg.Projects[0].Merge.MovedRounds++
		if err := r.reconfigure(cfg); err != nil {
			t.Fatal(err)
		}
		before := len(r.events("a2", model.EventGateVerdict))
		passOn(r)
		r.until(r.taskIn("a2", model.TaskDone))
		r.wantMerges(merged43)
		if got := len(r.events("a2", model.EventGateVerdict)) - before; got != 1 {
			t.Errorf("gate verdicts of a2 after the reload = %d, want 1", got)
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
