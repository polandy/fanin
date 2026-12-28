package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// laggingSync is a forge that updates branches asynchronously: after an accepted update the PR still answers the old
// head for lag reads, then the next head. Every head but the last is behind the base.
type laggingSync struct {
	mu      sync.Mutex
	f       *fakeForge
	heads   []string
	lag     int
	updates []string
	// answers are the errors of the updates in turn; the last one repeats, none accepts every update.
	answers []error
	// readErr fails the first PR read after an update.
	readErr error
	// fresh says the base has not moved yet: every head holds it.
	fresh bool
	// stuck leaves the PR on its head for the first stuck updates.
	stuck int
}

func (b *laggingSync) Behind(_ context.Context, _ config.Project, _ int, head string) (int, error) {
	offLoop("BaseSync.Behind")
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fresh || head == b.heads[len(b.heads)-1] {
		return 0, nil
	}
	return 1, nil
}

func (b *laggingSync) UpdateBranch(_ context.Context, _ config.Project, _ int, head string) (string, error) {
	offLoop("BaseSync.UpdateBranch")
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updates = append(b.updates, head)
	n := len(b.updates)
	i := slices.Index(b.heads, head)
	if n > b.stuck && i >= 0 && i+1 < len(b.heads) {
		var prs []forge.PR
		for range b.lag {
			prs = append(prs, headed(greenPR(), head))
		}
		b.f.answer(append(prs, headed(greenPR(), b.heads[i+1]))...)
		if b.readErr != nil {
			b.f.mu.Lock()
			b.f.errs = append([]error{b.readErr}, make([]error, len(prs))...)
			b.f.mu.Unlock()
		}
	}
	if len(b.answers) == 0 {
		return "", nil
	}
	return "", b.answers[min(n, len(b.answers))-1]
}

func (b *laggingSync) updated() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.updates)
}

// syncRig is a green PR of a project with moved_rounds rounds on the forge bs, whose new heads bw compares.
func syncRig(t *testing.T, rounds int, bw BranchWork, bs *laggingSync) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Merge.MovedRounds = rounds
	r := prRig(t, cfg, headed(greenPR(), bs.heads[0]))
	bs.f, r.branches, r.baseSync = r.f, bw, bs
	r.start()
	r.report(r.startPR("a1", ""), donePR)
	return r
}

// untilSynced moves the clock from one gate read to the next until a1 is in state.
func (r *mergeRig) untilSynced(state model.TaskState) {
	r.t.Helper()
	const reads = 100
	for range reads {
		r.noBackground()
		if r.task("a1").State == state {
			return
		}
		due, ok := r.timers("a1")[gate.TimerRetry]
		if !ok {
			continue
		}
		if wait := due.Sub(r.clk.Now()); wait > 0 {
			r.advance(wait)
		}
	}
	r.t.Fatalf("a1 = %s after %d gate reads, want %s; detail %q", r.task("a1").State, reads, state, r.lastDetail("a1"))
}

func fiveSyncs() []string { return []string{"h0", "h1", "h2", "h3", "h4", "h5"} }

// see SCENARIOS MG-37
func TestOwnSyncLaggingForge(t *testing.T) {
	parallel(t)
	t.Run("MG-37_five_updates_the_forge_applies_late_ask_no_owner_and_go_out_once_per_head", func(t *testing.T) {
		bs := &laggingSync{heads: fiveSyncs(), lag: 3}
		r := syncRig(t, 3, &mergeOnlyBranches{only: true}, bs)
		r.untilSynced(model.TaskDone)
		if diff := cmp.Diff(bs.heads[:5], bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"h5"}, r.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
		if got := len(r.events("a1", model.EventGateVerdict)); got != len(bs.heads) {
			t.Errorf("gate verdicts = %d, want one for each of the %d heads", got, len(bs.heads))
		}
	})

	t.Run("MG-37_a_moved_head_refusal_because_the_own_update_landed_is_not_counted", func(t *testing.T) {
		// The first update stays without effect past the grace and counts 1 of 2; the second is refused as moved
		// because the first landed, which must not count 2 of 2.
		bs := &laggingSync{heads: []string{"h0", "h1"}, lag: 1, stuck: 1,
			answers: []error{nil, fmt.Errorf("%w: expected head sha", forge.ErrHeadMoved)}}
		r := syncRig(t, 2, &mergeOnlyBranches{only: true}, bs)
		r.untilSynced(model.TaskDone)
		if diff := cmp.Diff([]string{"h0", "h0"}, bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-37_a_worker_commit_on_top_of_the_own_sync_counts", func(t *testing.T) {
		bs := &laggingSync{heads: fiveSyncs(), lag: 3}
		r := syncRig(t, 2, &mergeOnlyBranches{only: false}, bs)
		r.untilSynced(model.TaskNeedsOwner)
		if diff := cmp.Diff([]string{"h0", "h1"}, bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
		if got := r.lastDetail("a1"); !strings.Contains(got, "moved in 2 consecutive") {
			t.Errorf("task detail = %q, want the moved-head question", got)
		}
		if got := r.m.boundHeads(); len(got) != 0 {
			t.Errorf("merge calls = %q, want none", got)
		}
	})

	t.Run("MG-37_an_unreadable_comparison_counts_nothing_and_the_new_head_merges", func(t *testing.T) {
		bs := &laggingSync{heads: []string{"h0", "h1"}, lag: 2}
		r := syncRig(t, 1, &mergeOnlyBranches{err: errors.New("git fetch: offline")}, bs)
		r.untilSynced(model.TaskDone)
		if diff := cmp.Diff([]string{"h1"}, r.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-37
func TestOwnSyncEdges(t *testing.T) {
	parallel(t)
	for name, lag := range map[string]int{"still_shows_the_old_head": 3, "shows_the_new_head": 1} {
		t.Run("MG-37_a_go_while_the_forge_"+name+"_sends_no_second_update_and_counts_nothing", func(t *testing.T) {
			bs := &laggingSync{heads: []string{"h0", "h1"}, lag: lag, fresh: true}
			cfg := mergeConfig()
			cfg.Projects[0].Merge.Policy, cfg.Projects[0].Merge.MovedRounds = config.MergePolicyGo, 1
			r := prRig(t, cfg, headed(greenPR(), "h0"))
			bs.f, r.branches, r.baseSync = r.f, &mergeOnlyBranches{only: true}, bs
			r.start()
			r.readyPR()
			bs.mu.Lock()
			bs.fresh = false
			bs.mu.Unlock()
			r.goMerge("a1")
			r.until(func() bool { return len(bs.updated()) == 1 })
			r.noBackground()
			r.goMerge("a1")
			r.noBackground()
			r.untilHead("h1")
			if got := len(bs.updated()); got != 1 {
				t.Errorf("branch updates = %d, want 1", got)
			}
			if got := r.task("a1").State; got != model.TaskGating {
				t.Errorf("task = %s, want %s: the new head waits for its go", got, model.TaskGating)
			}
		})
	}

	t.Run("MG-37_a_new_head_behind_the_base_that_cannot_be_compared_counts", func(t *testing.T) {
		bs := &laggingSync{heads: []string{"h0", "h1", "h2"}, lag: 2}
		r := syncRig(t, 1, &mergeOnlyBranches{err: errors.New("git fetch: offline")}, bs)
		r.untilSynced(model.TaskNeedsOwner)
		if diff := cmp.Diff([]string{"h0"}, bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-37_a_new_head_that_cannot_be_compared_at_once_is_compared_by_the_next_gate_turn", func(t *testing.T) {
		bs := &laggingSync{heads: []string{"h0", "h1"}}
		r := syncRig(t, 1, &flakyBranches{}, bs)
		r.untilSynced(model.TaskDone)
		if diff := cmp.Diff([]string{"h0"}, bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-37_an_unreadable_head_after_the_update_is_read_again_and_counts_nothing", func(t *testing.T) {
		bs := &laggingSync{heads: []string{"h0", "h1"}, lag: 2, readErr: errors.New("forge: HTTP 502")}
		r := syncRig(t, 1, &mergeOnlyBranches{only: true}, bs)
		r.untilSynced(model.TaskDone)
		if diff := cmp.Diff([]string{"h0"}, bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-37_a_comparison_that_works_again_finds_the_own_sync", func(t *testing.T) {
		bs := &laggingSync{heads: []string{"h0", "h1", "h2"}, lag: 2}
		r := syncRig(t, 1, &flakyBranches{}, bs)
		r.untilSynced(model.TaskDone)
		if diff := cmp.Diff([]string{"h0", "h1"}, bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-37_a_restart_that_lost_the_sync_compares_the_head_and_counts_nothing", func(t *testing.T) {
		bs := &laggingSync{heads: []string{"h0", "h1"}, lag: 2,
			answers: []error{nil, fmt.Errorf("%w: expected head sha", forge.ErrHeadMoved)}}
		r := syncRig(t, 1, &mergeOnlyBranches{only: true}, bs)
		r.until(func() bool { return len(bs.updated()) == 1 })
		r.noBackground()
		r.onLoop(func(context.Context) { clear(r.s.syncs) })
		// The forge shows the finished update only once the second one is refused.
		bs.mu.Lock()
		bs.lag = 0
		bs.mu.Unlock()
		r.untilSynced(model.TaskDone)
		if diff := cmp.Diff([]string{"h0", "h0"}, bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
	})
}

// flakyBranches answers OnlyMerges with an error first, then with a base merge.
type flakyBranches struct {
	fakeBranchWork
	asked bool
}

func (b *flakyBranches) OnlyMerges(context.Context, config.Project, string, string, string) (bool, error) {
	offLoop("BaseMerges.OnlyMerges")
	if !b.asked {
		b.asked = true
		return false, errors.New("git fetch: offline")
	}
	return true, nil
}

// untilHead moves the clock from one gate read to the next until a1 has a green verdict of head.
func (r *mergeRig) untilHead(head string) {
	r.t.Helper()
	for !slices.Contains(r.greenHeads(prNumber), head) {
		r.noBackground()
		due, ok := r.timers("a1")[gate.TimerRetry]
		if !ok && !slices.Contains(r.greenHeads(prNumber), head) {
			r.t.Fatalf("no gate read is due and %s has no green verdict", head)
		}
		if wait := due.Sub(r.clk.Now()); ok && wait > 0 {
			r.advance(wait)
		}
	}
}

// see SCENARIOS CH-77
func TestGivenUpMergeFreesItsLane(t *testing.T) {
	parallel(t)
	t.Run("CH-77_a_merge_given_up_on_a_green_head_starts_the_next_task_of_the_lane", func(t *testing.T) {
		cfg := mergeConfig()
		p := &cfg.Projects[0]
		p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial, p.Merge.MovedRounds = 2, 2, 2, true, 1
		p.SerialParallel = config.SerialParallelLanes
		p.Lanes = []config.Lane{{Name: "ui", Paths: []string{"internal/api/web/**"}}, {Name: "backend"}}
		bs := &laggingSync{heads: []string{"h0", "h1"}, stuck: 1}
		r := prRig(t, cfg, headed(greenPR(), "h0"))
		bs.f, r.branches, r.baseSync = r.f, &mergeOnlyBranches{only: true}, bs
		r.start()
		r.addTask(inLane("a1", "ui"))
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		r.report(r.run(RunID("a1", 1)), donePR)
		r.untilSynced(model.TaskNeedsOwner)
		if got := r.lastStateAttrs("a1")[model.AttrMergeGivenUp]; got != model.AttrTrue {
			t.Errorf("task_state %s = %q, want %q", model.AttrMergeGivenUp, got, model.AttrTrue)
		}
		before := r.task("a1")
		r.addTask(inLane("a2", "ui"))
		r.mustStart("a2")
		if got := r.task("a1"); got.State != model.TaskNeedsOwner || got.PR != before.PR || got.Branch != before.Branch {
			t.Errorf("a1 = %s, PR %d, branch %q; want %s, PR %d, branch %q", got.State, got.PR, got.Branch,
				model.TaskNeedsOwner, before.PR, before.Branch)
		}
	})
}

// see SCENARIOS CH-77
func TestMergeGivenUpAttr(t *testing.T) {
	parallel(t)
	refused := fmt.Errorf("%w: merge conflict", forge.ErrNotMergeable)
	for name, rig := range map[string]func(t *testing.T) *mergeRig{
		"a_failed_merge": func(t *testing.T) *mergeRig {
			r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, codeFile)
			r.m.err = errMerge
			return r
		},
		"a_conflict_after_the_last_run": func(t *testing.T) *mergeRig {
			r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, codeFile)
			r.m.err = refused
			return r
		},
	} {
		t.Run("CH-77_"+name+"_marks_the_question_as_a_given_up_merge", func(t *testing.T) {
			r := rig(t)
			r.start()
			r.readyPR()
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			if got := r.lastStateAttrs("a1")[model.AttrMergeGivenUp]; got != model.AttrTrue {
				t.Errorf("task_state %s = %q, want %q", model.AttrMergeGivenUp, got, model.AttrTrue)
			}
		})
	}
}
