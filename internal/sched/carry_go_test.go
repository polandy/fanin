package sched

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// mergeOnlyBranches answers OnlyMerges with only and records the heads it was asked about.
type mergeOnlyBranches struct {
	fakeBranchWork
	only bool
	err  error
	asks [][2]string
}

func (b *mergeOnlyBranches) OnlyMerges(_ context.Context, _, from, to string) (bool, error) {
	offLoop("BaseMerges.OnlyMerges")
	b.asks = append(b.asks, [2]string{from, to})
	return b.only, b.err
}

// movedRig is a go-policy PR whose first merge the forge refuses as moved while the PR already shows movedHead.
func movedRig(t *testing.T, b *mergeOnlyBranches) *mergeRig {
	t.Helper()
	r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
	r.branches = b
	r.m.first = fmt.Errorf("%w: expected head sha didn't match current head ref (HTTP 422)", forge.ErrHeadMoved)
	r.m.during = func() { r.f.answer(movedPR()) }
	r.start()
	r.readyPR()
	r.goMerge("a1")
	return r
}

func TestGoAcrossMovedHead(t *testing.T) {
	t.Run("MG-33_a_422_on_merge_re-gates_the_new_head_and_merges_it_when_only_the_base_came_in", func(t *testing.T) {
		b := &mergeOnlyBranches{only: true}
		r := movedRig(t, b)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.m.boundHeads(); len(got) != 2 || got[1] != movedHead {
			t.Errorf("bound heads = %q, want the old head, then %s", got, movedHead)
		}
		for _, q := range r.events("a1", model.EventTaskState) {
			if q == string(model.TaskNeedsOwner) {
				t.Errorf("task states = %q, want no owner question", r.events("a1", model.EventTaskState))
			}
		}
		if len(b.asks) == 0 || b.asks[0][1] != movedHead {
			t.Errorf("OnlyMerges asks = %v, want one for %s", b.asks, movedHead)
		}
	})
	t.Run("MG-33_a_content_commit_after_the_go_asks_for_a_go_again", func(t *testing.T) {
		r := movedRig(t, &mergeOnlyBranches{only: false})
		r.verdicts(2)
		r.quiet()
		if got := r.m.boundHeads(); len(got) != 1 {
			t.Errorf("bound heads = %q, want only the refused attempt", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})
	t.Run("MG-33_an_unreadable_history_asks_for_a_go_again", func(t *testing.T) {
		r := movedRig(t, &mergeOnlyBranches{err: fmt.Errorf("git fetch: offline")})
		r.verdicts(2)
		r.quiet()
		if got := r.m.boundHeads(); len(got) != 1 {
			t.Errorf("bound heads = %q, want only the refused attempt", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})
}

func TestBaseMergedHeadTaskUnreadable(t *testing.T) {
	t.Run("MG-33_an_unreadable_task_carries_no_go", func(t *testing.T) {
		clk := clock.NewManual(epoch)
		var log strings.Builder
		s := &Scheduler{d: Deps{
			Store:    closedStore(t, clk),
			Gates:    unitGates{},
			Branches: &mergeOnlyBranches{only: true},
			Log:      slog.New(slog.NewTextHandler(&log, nil)),
		}}
		j := mergeJob{run: model.Run{ID: "r1", TaskID: "a1"}}
		if got := s.baseMergedHead(t.Context(), j, "a1"); got != "" {
			t.Errorf("baseMergedHead = %q, want none for an unreadable task", got)
		}
		if !strings.Contains(log.String(), "read task a1") {
			t.Errorf("log = %q, want the unreadable task named", log.String())
		}
	})
}
