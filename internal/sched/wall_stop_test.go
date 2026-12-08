package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// wipHash and commitParse are a saved WIP commit and a commit past the base.
const (
	wipHash     = "def5678"
	commitParse = "abc1234 parse the header"
)

// wallStopHarness is a wallConfig harness with one run per task, the owner service and branch work whose branch
// holds commits past the base.
func wallStopHarness(t *testing.T, commits ...string) (*harness, *fakeBranchWork, *owner.Service) {
	t.Helper()
	cfg := wallConfig()
	cfg.Projects[0].Budgets.MaxRunsPerTask = 1
	h := newHarness(t, cfg)
	svc := h.withOwner()
	bw := &fakeBranchWork{rt: h.rt, log: BranchLog{Commits: commits}}
	h.branches = bw
	return h, bw, svc
}

// wallOut keeps run working on feat/a1 until it passes the wall.
func (h *harness) wallOut(run model.Run) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, branchA1) })
	h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
	h.advance(workerTimeout)
	h.alive(run)
	h.advance(run.StartedAt.Add(wallMax).Sub(h.clk.Now()))
}

// answerLabel answers q of task id with the option labelled label.
func answerLabel(t *testing.T, svc *owner.Service, id model.TaskID, q model.OwnerQuestion, label string) {
	t.Helper()
	i := slices.IndexFunc(q.Options, func(o model.Option) bool { return o.Label == label })
	if i < 0 {
		t.Fatalf("question %q has no option %q: %q", q.Question, label, labels(q))
	}
	answer(t, svc, id, q, strconv.Itoa(i+1))
}

func TestWallStopKeepsTheWork(t *testing.T) {
	t.Run("AW-51_a_pause_at_the_run_limit_saves_the_work_after_the_stop_and_then_asks", func(t *testing.T) {
		h, bw, _ := wallStopHarness(t, commitParse)
		bw.saved = wipHash
		h.start()
		run := h.startOwner("a1")
		h.wallOut(run)
		q := h.stuckQuestion("a1")
		tree, _ := WorktreeOf(h.cfg.Projects[0], h.task("a1"), run.Hint)
		saves := bw.calls()
		if len(saves) != 1 {
			t.Fatalf("saves = %+v, want one", saves)
		}
		if s := saves[0]; s.tree != tree || s.branch != branchA1 || !slices.Contains(s.stopped, run.Worker.Agent) ||
			!strings.Contains(s.message, "run 1") {
			t.Errorf("save = %+v, want %s on feat/a1 after %s stopped, naming run 1", s, tree, run.Worker.Agent)
		}
		if got := h.events("a1", model.EventWorkSaved); len(got) != 1 || !strings.Contains(got[0], wipHash) {
			t.Errorf("work_saved = %q, want one naming def5678", got)
		}
		if !slices.Contains(labels(q), owner.StuckShip) {
			t.Errorf("options = %q, want %q", labels(q), owner.StuckShip)
		}
	})

	t.Run("AW-51_a_failed_push_with_local_commits_and_a_dirty_tree_is_logged_and_still_offers_to_ship",
		func(t *testing.T) {
			h, bw, _ := wallStopHarness(t, commitParse, "bcd2345 test the parser")
			bw.saveErr = errors.New("git push: rejected")
			h.start()
			run := h.startOwner("a1")
			h.wallOut(run)
			q := h.stuckQuestion("a1")
			if got := recommended(t, q); got != owner.StuckShip {
				t.Errorf("recommended = %q, want %q", got, owner.StuckShip)
			}
			if got := h.events("a1", model.EventWorkSaved); len(got) != 1 || !strings.Contains(got[0], "rejected") {
				t.Errorf("work_saved = %q, want one naming the failed push", got)
			}
			h.until(h.logged("cannot save the spent run's work"))
		})

	for _, tc := range []struct {
		name    string
		commits []string
		logErr  error
		want    string
	}{
		{"committed_work_recommends_open_pr", []string{commitParse}, nil, owner.StuckShip},
		{"no_commit_past_the_base_recommends_cancel", nil, nil, owner.StuckCancel},
		{"an_unreadable_branch_recommends_resume", nil, errors.New("git log: bad revision"), owner.StuckResume},
	} {
		t.Run("AW-52_"+tc.name, func(t *testing.T) {
			h, bw, _ := wallStopHarness(t, tc.commits...)
			bw.logErr = tc.logErr
			h.start()
			h.wallOut(h.startOwner("a1"))
			q := h.stuckQuestion("a1")
			if got := recommended(t, q); got != tc.want {
				t.Errorf("recommended = %q of %q, want %q", got, labels(q), tc.want)
			}
		})
	}

	t.Run("AW-52_open_pr_starts_a_run_that_only_ships_the_branch", func(t *testing.T) {
		h, _, svc := wallStopHarness(t, commitParse)
		h.start()
		h.wallOut(h.startOwner("a1"))
		answerLabel(t, svc, "a1", h.stuckQuestion("a1"), owner.StuckShip)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		got := h.startSpec(AgentName("a1", 2)).Prompt
		if want := fmt.Sprintf(shipNote, baseMain); !strings.Contains(got, want) {
			t.Errorf("ship run prompt lacks %q:\n%s", want, got)
		}
	})

	t.Run("AW-53_a_run_past_the_limit_reads_as_an_extra_run_granted_by_the_owner", func(t *testing.T) {
		h, _, svc := wallStopHarness(t, commitParse)
		h.start()
		h.wallOut(h.startOwner("a1"))
		answerLabel(t, svc, "a1", h.stuckQuestion("a1"), owner.StuckResume)
		next := RunID("a1", 2)
		h.until(h.runIn(next, model.RunWorking))
		h.wallOut(h.run(next))
		h.until(h.taskIn("a1", model.TaskPaused))
		got := h.lastTaskDetail("a1")
		if want := "; 1 of 1 runs used, 1 extra granted by the owner"; !strings.HasSuffix(got, want) {
			t.Errorf("task detail = %q, want it to end in %q", got, want)
		}
	})
}
