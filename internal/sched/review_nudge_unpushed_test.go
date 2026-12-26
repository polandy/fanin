package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// pastHead is one worktree read: the tree and the pushed head it counted from.
type pastHead struct {
	tree, head string
}

// aheadBranches is a fakeBranchWork whose Ahead answers ahead and aheadErr and records each read.
type aheadBranches struct {
	*fakeBranchWork
	mu       sync.Mutex
	ahead    TreeAhead
	aheadErr error
	reads    []pastHead
}

// Ahead answers the worktree read of the review repolls (SCENARIOS GH-117).
func (f *aheadBranches) Ahead(_ context.Context, tree, head string) (TreeAhead, error) {
	offLoop("BranchWork.Ahead")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, pastHead{tree: tree, head: head})
	return f.ahead, f.aheadErr
}

// aheadScans is the worktree reads so far.
func (f *aheadBranches) aheadScans() []pastHead {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pastHead(nil), f.reads...)
}

// aheadRig is the unpushed-commit rig whose worktree reads answer ahead and err.
func aheadRig(t *testing.T, ahead TreeAhead, err error) (*mergeRig, *aheadBranches) {
	t.Helper()
	r, bw := unpushedRig(t, reviewRedPR())
	ab := &aheadBranches{fakeBranchWork: bw, ahead: ahead, aheadErr: err}
	r.branches = ab
	return r, ab
}

// repollsSpent reports the PR of run after one review nudge and lets the gate read it ReviewRepolls times.
func (r *mergeRig) repollsSpent(run model.Run) {
	r.t.Helper()
	r.redRound(run, 1)
	r.report(run, donePR)
	for range ReviewRepolls {
		due := r.clk.Now().Add(ReviewRepoll)
		r.until(func() bool { return r.timers("a1")[gate.TimerPoll].Equal(due) })
		r.advance(ReviewRepoll)
	}
}

// see SCENARIOS GH-117
func TestReviewRepollUnpushed(t *testing.T) {
	parallel(t)
	t.Run("GH-117_a_clean_tree_with_commits_past_the_head_gets_one_nudge_instead_of_the_pause", func(t *testing.T) {
		r, bw := aheadRig(t, TreeAhead{Clean: true, Commits: 3}, nil)
		r.start()
		run := r.startPR("a1", "")
		r.repollsSpent(run)
		pushes := len(bw.pushScans())
		text := r.nudgedWith(run, 2)
		if !strings.Contains(text, headOld+", the head the review read, and your worktree holds 3 commits") || !strings.Contains(text, "fanin_verify") {
			t.Errorf("nudge = %q, want the commits past %s and the verify before the push", text, headOld)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want running", got)
		}
		if got := r.run(run.ID).Budget.ReviewNudges; got != 1 {
			t.Errorf("review nudges counted = %d, want 1", got)
		}
		if scans := bw.aheadScans(); len(scans) != 1 || scans[0].head != headOld || scans[0].tree != r.treeOf(run.Hint) {
			t.Errorf("worktree reads = %+v, want one of %s", scans, headOld)
		}
		if got := len(bw.pushScans()); got != pushes {
			t.Errorf("fanind pushes = %d, want none past the %d of the reports", got, pushes)
		}
	})

	t.Run("GH-117_the_second_time_on_the_same_head_pauses_as_before", func(t *testing.T) {
		r, bw := aheadRig(t, TreeAhead{Clean: true, Commits: 3}, nil)
		r.start()
		run := r.startPR("a1", "")
		r.repollsSpent(run)
		r.nudgedWith(run, 2)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := r.lastDetail("a1"); !strings.Contains(got, "review nudged on this head") {
			t.Errorf("task detail = %q, want the pause of today", got)
		}
		if got := len(r.rt.sent(run.Worker.Agent)); got != 2 {
			t.Errorf("nudges sent = %d, want 2", got)
		}
		if got := len(bw.aheadScans()); got != 1 {
			t.Errorf("worktree reads = %d, want 1", got)
		}
	})

	for _, tc := range []struct {
		name  string
		ahead TreeAhead
		err   error
		log   string
	}{
		{name: "nothing_unpushed", ahead: TreeAhead{Clean: true}},
		{name: "uncommitted_files", ahead: TreeAhead{Commits: 2}},
		{name: "an_unreadable_worktree", err: errors.New("git rev-list: bad revision"), log: "worktree unread"},
	} {
		t.Run("GH-117_"+tc.name+"_pauses_as_before", func(t *testing.T) {
			r, bw := aheadRig(t, tc.ahead, tc.err)
			r.start()
			run := r.startPR("a1", "")
			r.repollsSpent(run)
			r.until(r.taskIn("a1", model.TaskPaused))
			if got := len(r.rt.sent(run.Worker.Agent)); got != 1 {
				t.Errorf("nudges sent = %d, want the review one", got)
			}
			if got := len(bw.aheadScans()); got != 1 {
				t.Errorf("worktree reads = %d, want 1", got)
			}
			if got := r.lastDetail("a1"); !strings.Contains(got, "review nudged on this head") {
				t.Errorf("task detail = %q, want the pause of today", got)
			}
			if tc.log != "" && !strings.Contains(r.logs.String(), tc.log) {
				t.Errorf("logs lack %q", tc.log)
			}
		})
	}
}

// see SCENARIOS GH-117
func TestGitAhead(t *testing.T) {
	git := func(args ...string) []string { return append([]string{gitBin, "-C", treeA1}, args...) }
	status := git("status", "--porcelain")
	count := git("rev-list", "--count", headOld+"..HEAD", "--")
	type step struct {
		argv  []string
		reply testutil.Reply
	}
	for _, tc := range []struct {
		name    string
		steps   []step
		want    TreeAhead
		wantErr bool
	}{
		{"a_clean_tree_counts_the_commits_past_the_head", []step{{status, testutil.Reply{}},
			{count, testutil.Reply{Stdout: "3\n"}}}, TreeAhead{Clean: true, Commits: 3}, false},
		{"uncommitted_files_are_not_clean", []step{{status, testutil.Reply{Stdout: " M a.go\n"}},
			{count, testutil.Reply{Stdout: "0\n"}}}, TreeAhead{}, false},
		{"an_unreadable_status_is_an_error", []step{{status, testutil.Reply{ExitCode: 128, Stderr: badRevision}}},
			TreeAhead{}, true},
		{"an_unknown_head_is_an_error", []step{{status, testutil.Reply{}},
			{count, testutil.Reply{ExitCode: 128, Stderr: badRevision}}}, TreeAhead{}, true},
		{"a_garbled_count_is_an_error", []step{{status, testutil.Reply{}}, {count, testutil.Reply{Stdout: "x\n"}}},
			TreeAhead{}, true},
	} {
		t.Run("GH-117_"+tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			for _, s := range tc.steps {
				r.Expect(s.argv, s.reply)
			}
			got, err := GitBranchWork{Runner: r}.Ahead(t.Context(), treeA1, headOld)
			r.Done()
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("Ahead = %+v, %v; want %+v, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// see SCENARIOS GH-117
func TestGH117AheadOfFaults(t *testing.T) {
	st := openStore(t)
	p, run := config.Project{Name: projAlpha}, model.Run{ID: "r1", TaskID: "a1"}
	if _, ok, err := (&Scheduler{d: Deps{Store: st}}).aheadOf(t.Context(), p, run); ok || err != nil {
		t.Errorf("aheadOf without a BranchWork = %v, %v; want nothing to read", ok, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	bw := &aheadBranches{fakeBranchWork: &fakeBranchWork{}}
	if _, _, err := (&Scheduler{d: Deps{Store: st, Branches: bw}}).aheadOf(t.Context(), p, run); err == nil {
		t.Error("aheadOf on a closed store = nil, want an error")
	}
}

// see SCENARIOS GH-117
func TestGH117UnreadNudgesFailClosed(t *testing.T) {
	st := openStore(t)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	g, _ := newUnitGate(t, Deps{Store: st})
	err := g.unpushedOrPause(t.Context(), config.Project{Name: projAlpha}, model.Run{ID: "r1", TaskID: "a1"}, 42, headOld,
		"spent repolls")
	if err == nil {
		t.Error("unpushedOrPause with unreadable nudges = nil, want an error, never a pause or a nudge")
	}
}
