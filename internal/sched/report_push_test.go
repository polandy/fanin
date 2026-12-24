package sched

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
)

// The heads and the refused push of the unpushed-commit tests.
const (
	headOld     = "head1"
	headNewer   = "head3"
	pushRefused = "git push: rejected (non-fast-forward)"
	badRevision = "git rev-list: bad revision"
	noRoute     = "git push: No route to host"
)

// refusedPush is a push origin refused because it has another head; its text is the git text alone.
type refusedPush string

func (e refusedPush) Error() string { return string(e) }

// Is matches ErrPushRejected.
func (e refusedPush) Is(target error) bool { return target == ErrPushRejected }

// unpushedRig is a merge rig whose forge shows headOld and whose worktrees go through bw.
func unpushedRig(t *testing.T, first forge.PR) (*mergeRig, *fakeBranchWork) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	r := prRig(t, cfg, headed(first, headOld))
	r.bw = &fakeBranchWork{rt: r.rt, remote: headOld}
	r.branches = r.bw
	r.withOwner()
	return r, r.bw
}

// headDue waits until the head is due to be read again, one retry interval from now.
func (r *mergeRig) headDue() {
	r.t.Helper()
	due := r.clk.Now().Add(gate.RetryInterval)
	r.until(func() bool { return r.timers("a1")[TimerHeadRetry].Equal(due) })
}

// pushTryDue waits until the retry after the n-th try in a row is armed, a doubling interval from now.
func (r *mergeRig) pushTryDue(n int) {
	r.t.Helper()
	due := r.clk.Now().Add(gate.RetryInterval << (n - 1))
	r.until(func() bool { return r.timers("a1")[TimerHeadRetry].Equal(due) })
}

// retryRefused lets every try but the last be refused and starts the last one.
func (r *mergeRig) retryRefused() {
	r.t.Helper()
	for n := 1; n < gate.MaxReadErrors; n++ {
		r.pushTryDue(n)
		if q := r.questionsOf("a1"); q != 0 {
			r.t.Fatalf("questions after try %d = %d, want none before the last", n, q)
		}
		r.advance(gate.RetryInterval << (n - 1))
	}
}

// answerPush sets what the next pushes and origin's head answer.
func (f *fakeBranchWork) answerPush(tip string, pushErr error, remote string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tip, f.pushErr, f.remote = tip, pushErr, remote
}

// failRemote makes the next reads of origin's head fail with err, nil lets them answer.
func (f *fakeBranchWork) failRemote(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.remoteErr = err
}

// onPRBranch puts run on the head branch of the PR it reports.
func (r *mergeRig) onPRBranch(run model.Run) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, headBranch) })
}

// startedOn is the details of gate starts on heads.
func startedOn(heads ...string) []string {
	var out []string
	for _, h := range heads {
		out = append(out, headAt(prNumber, h))
	}
	return out
}

// see SCENARIOS GH-100
func TestReportWithUnpushedCommits(t *testing.T) {
	t.Run("GH-100_the_unpushed_commits_are_pushed_before_the_head_is_read_and_the_gate_reads_the_pushed_head", func(t *testing.T) {
		r, bw := unpushedRig(t, reviewRedPR())
		bw.tip = headSecond
		reads := -1
		bw.onPush = func() {
			reads = r.f.prReads()
			r.f.answer(headed(greenPR(), headSecond))
		}
		r.start()
		run := r.startPR("a1", "")
		tree := r.treeOf(run.Hint)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if reads != 0 {
			t.Errorf("forge reads before the push = %d, want none", reads)
		}
		scans := bw.pushScans()
		if len(scans) != 1 || scans[0].tree != tree || scans[0].branch == "" {
			t.Errorf("scans = %+v, want one in %s", scans, tree)
		}
		if d := cmp.Diff(startedOn(headSecond), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
	})

	t.Run("GH-100_a_forge_that_still_shows_the_old_head_is_read_again_and_the_old_head_is_not_gated", func(t *testing.T) {
		r, bw := unpushedRig(t, reviewRedPR())
		r.start()
		run := r.startPR("a1", "")
		r.reviewRound(run, 1)
		bw.mu.Lock()
		bw.tip = headSecond
		bw.mu.Unlock()
		r.report(run, donePR)
		r.headDue()
		if d := cmp.Diff(startedOn(headOld), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts before the forge shows the push (-want +got):\n%s", d)
		}
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if d := cmp.Diff(startedOn(headOld, headSecond), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
	})

	for _, tc := range []struct {
		name  string
		err   error
		tries int
	}{
		{"a_refused_push", refusedPush(pushRefused), gate.MaxReadErrors},
		{"an_unreadable_scan", errors.New(badRevision), 1},
		{"a_push_that_failed_on_the_network", errors.New(noRoute), 1},
	} {
		t.Run("GH-100_"+tc.name+"_starts_no_gate_and_asks_once_with_the_git_error", func(t *testing.T) {
			r, bw := unpushedRig(t, greenPR())
			bw.answerPush(headSecond, tc.err, headOld)
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			if tc.tries > 1 {
				r.retryRefused()
			}
			q := r.stuckQuestion("a1")
			if !strings.Contains(q.Question, UnpushedDetail+"#42: "+tc.err.Error()) {
				t.Errorf("question = %q, want the git error", q.Question)
			}
			r.quiet()
			if n := r.questionsOf("a1"); n != 1 {
				t.Errorf("questions = %d, want one", n)
			}
			if got := r.events("a1", model.EventGateStarted); len(got) != 0 {
				t.Errorf("gate starts = %q, want none", got)
			}
			if got := r.f.prReads(); got != 0 {
				t.Errorf("forge reads = %d, want none", got)
			}
			if got := r.run(run.ID).State; got != model.RunReported {
				t.Errorf("run = %s, want it kept %s", got, model.RunReported)
			}
			if got := len(bw.pushScans()); got != tc.tries {
				t.Errorf("push tries = %d, want %d", got, tc.tries)
			}
		})
	}

	t.Run("GH-100_a_newer_head_after_a_hygiene_nudge_on_the_pushed_head_is_gated", func(t *testing.T) {
		r, bw := unpushedRig(t, greenPR())
		bw.tip = headSecond
		r.f.answer(headed(greenPR(), headSecond))
		r.hygiene = &fakeHygiene{reps: []hygiene.Report{{Violations: []string{titleRule}}}}
		r.start()
		run := r.startPR("a1", "")
		r.onPRBranch(run)
		r.redRound(run, 1)
		if got := r.events("a1", model.EventGateStarted); len(got) != 0 {
			t.Errorf("gate starts before the correction = %q, want none", got)
		}
		r.f.answer(headed(greenPR(), headNewer))
		r.report(run, donePR)
		r.gateStarts(1)
		r.until(r.taskIn("a1", model.TaskDone))
		if d := cmp.Diff(startedOn(headNewer), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
	})

	t.Run("GH-100_a_newer_head_the_forge_shows_instead_of_the_first_pushed_one_is_gated", func(t *testing.T) {
		r, bw := unpushedRig(t, greenPR())
		bw.tip = headSecond
		r.start()
		run := r.startPR("a1", "")
		r.onPRBranch(run)
		r.report(run, donePR)
		r.headDue()
		if got := r.events("a1", model.EventGateStarted); len(got) != 0 {
			t.Errorf("gate starts on the head from before the push = %q, want none", got)
		}
		r.f.answer(headed(greenPR(), headNewer))
		r.advance(gate.RetryInterval)
		r.gateStarts(1)
		r.until(r.taskIn("a1", model.TaskDone))
		if d := cmp.Diff(startedOn(headNewer), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
	})

	t.Run("GH-100_retry_gate_after_a_refused_push_pushes_again_and_gates_the_pushed_head", func(t *testing.T) {
		r, bw := unpushedRig(t, greenPR())
		bw.answerPush(headSecond, refusedPush(pushRefused), headOld)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.retryRefused()
		q := r.stuckQuestion("a1")
		if got := q.Options[q.Recommended].Label; got != owner.StuckRetryGate {
			t.Errorf("recommended %q, want %q", got, owner.StuckRetryGate)
		}
		bw.answerPush(headSecond, nil, headSecond)
		r.f.answer(headed(greenPR(), headSecond))
		answer(t, r.owner(), "a1", q, strconv.Itoa(q.Recommended+1))
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(bw.pushScans()); got != gate.MaxReadErrors+1 {
			t.Errorf("scans = %d, want one per head check", got)
		}
		if d := cmp.Diff(startedOn(headSecond), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
	})

	for _, tc := range []struct {
		name string
		err  error
	}{{"after_the_push", nil}, {"with_the_push_refused", refusedPush(pushRefused)}} {
		t.Run("GH-100_a_task_canceled_while_git_runs_starts_nothing_"+tc.name, func(t *testing.T) {
			r, bw := unpushedRig(t, greenPR())
			in, out := make(chan struct{}), make(chan struct{})
			bw.pushErr = tc.err
			bw.onPush = func() { close(in); <-out }
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			r.untilOff(func() bool {
				select {
				case <-in:
					return true
				default:
					return false
				}
			})
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "")
			})
			close(out)
			r.noBackground()
			if got := len(bw.pushScans()); got != 1 {
				t.Errorf("scans = %d, want the one the cancel raced", got)
			}
			if got := r.events("a1", model.EventGateStarted); len(got) != 0 {
				t.Errorf("gate starts = %q, want none", got)
			}
			if n := r.questionsOf("a1"); n != 0 {
				t.Errorf("questions = %d, want none", n)
			}
		})
	}
}

// see SCENARIOS GH-100
func TestRefusedPushOfAReport(t *testing.T) {
	refused := refusedPush(pushRefused)
	gatedOnceOnTheNewHead := func(t *testing.T, r *mergeRig) {
		t.Helper()
		r.until(r.taskIn("a1", model.TaskDone))
		if d := cmp.Diff(startedOn(headSecond), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("questions = %d, want none", n)
		}
	}
	reported := func(t *testing.T, remote string) (*mergeRig, *fakeBranchWork) {
		t.Helper()
		r, bw := unpushedRig(t, greenPR())
		bw.answerPush(headSecond, refused, remote)
		r.start()
		run := r.startPR("a1", "")
		r.onPRBranch(run)
		r.report(run, donePR)
		return r, bw
	}

	t.Run("GH-100_with_origin_at_the_worktree_head_gates_that_head_and_asks_nothing", func(t *testing.T) {
		r, bw := unpushedRig(t, greenPR())
		bw.answerPush(headSecond, refused, headSecond)
		r.f.answer(headed(greenPR(), headSecond))
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		gatedOnceOnTheNewHead(t, r)
		if got := len(bw.pushScans()); got != 1 {
			t.Errorf("push tries = %d, want one", got)
		}
	})

	for _, tc := range []struct {
		name    string
		tip     string
		pushErr error
	}{
		{"nothing_left_to_push", "", nil},
		{"a_push_refused_again", headSecond, refused},
	} {
		t.Run("GH-100_that_landed_by_the_retry_gates_only_the_new_head_after_"+tc.name, func(t *testing.T) {
			r, bw := reported(t, headOld)
			r.pushTryDue(1)
			if got := r.f.prReads(); got != 0 {
				t.Errorf("forge reads after the refused push = %d, want none", got)
			}
			bw.answerPush(tc.tip, tc.pushErr, headSecond)
			r.f.answer(headed(greenPR(), headSecond))
			r.advance(gate.RetryInterval)
			gatedOnceOnTheNewHead(t, r)
		})
	}

	t.Run("GH-100_that_landed_while_the_forge_still_shows_the_old_head_never_gates_the_old_head", func(t *testing.T) {
		r, bw := reported(t, headOld)
		r.pushTryDue(1)
		bw.answerPush("", nil, headSecond)
		r.advance(gate.RetryInterval)
		r.pushTryDue(2)
		if got := r.events("a1", model.EventGateStarted); len(got) != 0 {
			t.Errorf("gate starts on the old head = %q, want none", got)
		}
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(gate.RetryInterval << 1)
		gatedOnceOnTheNewHead(t, r)
	})

	for _, tc := range []struct {
		name string
		lags bool
	}{{"at_once", false}, {"after_the_forge_lagged", true}} {
		t.Run("GH-100_behind_a_newer_head_on_origin_gates_that_head_"+tc.name, func(t *testing.T) {
			r, bw := reported(t, headNewer)
			r.pushTryDue(1)
			bw.answerPush("", nil, headNewer)
			if !tc.lags {
				r.f.answer(headed(greenPR(), headNewer))
			}
			r.advance(gate.RetryInterval)
			if tc.lags {
				r.pushTryDue(2)
				if got := r.events("a1", model.EventGateStarted); len(got) != 0 {
					t.Errorf("gate starts on the old head = %q, want none", got)
				}
				r.f.answer(headed(greenPR(), headNewer))
				r.advance(gate.RetryInterval << 1)
			}
			r.until(r.taskIn("a1", model.TaskDone))
			if d := cmp.Diff(startedOn(headNewer), r.events("a1", model.EventGateStarted)); d != "" {
				t.Errorf("gate starts (-want +got):\n%s", d)
			}
			if n := r.questionsOf("a1"); n != 0 {
				t.Errorf("questions = %d, want none", n)
			}
		})
	}

	t.Run("GH-100_with_nothing_left_and_an_unread_origin_is_tried_again", func(t *testing.T) {
		r, bw := reported(t, headNewer)
		r.pushTryDue(1)
		bw.answerPush("", nil, "")
		bw.failRemote(errors.New(noRoute))
		r.advance(gate.RetryInterval)
		r.pushTryDue(2)
		if got := r.f.prReads(); got != 0 {
			t.Errorf("forge reads while origin is unread = %d, want none", got)
		}
		bw.failRemote(nil)
		bw.answerPush("", nil, headSecond)
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(gate.RetryInterval << 1)
		gatedOnceOnTheNewHead(t, r)
	})

	t.Run("GH-100_with_an_unread_origin_is_tried_again_and_the_question_names_both_errors", func(t *testing.T) {
		r, bw := unpushedRig(t, greenPR())
		bw.answerPush(headSecond, refused, "")
		bw.remoteErr = errors.New(noRoute)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.retryRefused()
		q := r.stuckQuestion("a1")
		if !strings.Contains(q.Question, UnpushedDetail+"#42: "+pushRefused) || !strings.Contains(q.Question, noRoute) {
			t.Errorf("question = %q, want both git errors", q.Question)
		}
		if got := r.events("a1", model.EventGateStarted); len(got) != 0 {
			t.Errorf("gate starts = %q, want none", got)
		}
	})

	t.Run("GH-100_followed_by_another_git_error_asks_at_once", func(t *testing.T) {
		r, bw := reported(t, headOld)
		r.pushTryDue(1)
		bw.answerPush(headSecond, errors.New(badRevision), headOld)
		r.advance(gate.RetryInterval)
		if q := r.stuckQuestion("a1"); !strings.Contains(q.Question, UnpushedDetail+"#42: "+badRevision) {
			t.Errorf("question = %q, want the last git error", q.Question)
		}
		if got := len(bw.pushScans()); got != 2 {
			t.Errorf("push tries = %d, want 2", got)
		}
	})

	for _, state := range []model.TaskState{model.TaskCanceled, model.TaskPaused} {
		t.Run("GH-100_of_a_task_"+string(state)+"_during_the_retries_asks_and_gates_nothing", func(t *testing.T) {
			r, bw := reported(t, headOld)
			r.pushTryDue(1)
			r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskState(ctx, "a1", state, "") })
			r.advance(gate.RetryInterval)
			r.until(func() bool { _, armed := r.timers("a1")[TimerHeadRetry]; return !armed })
			r.noBackground()
			if got := len(bw.pushScans()); got != 1 {
				t.Errorf("push tries = %d, want no other after the task moved on", got)
			}
			if got := r.events("a1", model.EventGateStarted); len(got) != 0 {
				t.Errorf("gate starts = %q, want none", got)
			}
			for _, q := range r.openQuestions() {
				if strings.Contains(q.Question, UnpushedDetail) {
					t.Errorf("question = %q, want none about the push", q.Question)
				}
			}
		})
	}
}

// see SCENARIOS GH-100, AW-65
func TestGitPushUnpushed(t *testing.T) {
	git := func(args ...string) []string { return append([]string{gitBin, "-C", treeA1}, args...) }
	count := git("rev-list", "--count", "HEAD", "--not", "--remotes=origin")
	revParse := git("rev-parse", "HEAD")
	push := git("push", "--no-verify", "origin", headSecond+":refs/heads/"+branchA1)
	type step struct {
		argv  []string
		reply testutil.Reply
	}
	refusedWith := func(stderr string) []step {
		return []step{{count, testutil.Reply{Stdout: "1\n"}}, {revParse, testutil.Reply{Stdout: headSecond + "\n"}},
			{push, testutil.Reply{ExitCode: 1, Stderr: stderr}}}
	}
	for _, tc := range []struct {
		name     string
		steps    []step
		head     string
		wantErr  bool
		rejected bool
	}{
		{"commits_are_pushed_and_the_new_head_is_returned", []step{{count, testutil.Reply{Stdout: "2\n"}},
			{revParse, testutil.Reply{Stdout: headSecond + "\n"}}, {push, testutil.Reply{}}}, headSecond, false, false},
		{"nothing_unpushed_pushes_nothing", []step{{count, testutil.Reply{Stdout: "0\n"}}}, "", false, false},
		{"a_failed_scan_is_an_error", []step{{count, testutil.Reply{ExitCode: 128, Stderr: badRevision}}}, "", true, false},
		{"a_garbled_scan_is_an_error", []step{{count, testutil.Reply{Stdout: "x\n"}}}, "", true, false},
		{"an_unreadable_head_is_an_error", []step{{count, testutil.Reply{Stdout: "1\n"}},
			{revParse, testutil.Reply{ExitCode: 128, Stderr: badRevision}}}, "", true, false},
		{"a_push_behind_origin_is_rejected_with_the_head", refusedWith(" ! [rejected] HEAD -> feat/a1 (fetch first)"),
			headSecond, true, true},
		{"a_non_fast_forward_push_is_rejected_with_the_head", refusedWith(pushRefused), headSecond, true, true},
		{"a_push_a_remote_hook_declined_is_another_error",
			refusedWith(" ! [remote rejected] HEAD -> feat/a1 (pre-receive hook declined)"), "", true, false},
		{"a_push_without_a_route_is_another_error", refusedWith(noRoute), "", true, false},
	} {
		t.Run("GH-100_"+tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			for _, s := range tc.steps {
				r.Expect(s.argv, s.reply)
			}
			head, pushed, err := GitBranchWork{Runner: r}.PushUnpushed(t.Context(), treeA1, branchA1)
			r.Done()
			if head != tc.head || pushed != (tc.head != "" && !tc.wantErr) || (err != nil) != tc.wantErr {
				t.Errorf("PushUnpushed = %q, %v, %v; want %q, error %v", head, pushed, err, tc.head, tc.wantErr)
			}
			var git *runtime.ExitError
			if errors.Is(err, ErrPushRejected) != tc.rejected || (tc.rejected && !errors.As(err, &git)) {
				t.Errorf("PushUnpushed = %v, want ErrPushRejected %v with the git error wrapped", err, tc.rejected)
			}
		})
	}

	t.Run("GH-100_a_run_without_a_branch_is_ErrNoBranch", func(t *testing.T) {
		_, _, err := GitBranchWork{Runner: testutil.NewRecordingRunner(t)}.PushUnpushed(t.Context(), treeA1, "")
		if !errors.Is(err, ErrNoBranch) {
			t.Errorf("PushUnpushed = %v, want ErrNoBranch", err)
		}
	})

	for _, tc := range []struct {
		name    string
		reply   testutil.Reply
		want    string
		wantErr bool
	}{
		{"is_what_origin_answers", testutil.Reply{Stdout: headSecond + "\trefs/heads/feat/a1\n"}, headSecond, false},
		{"of_a_branch_origin_lacks_is_an_error", testutil.Reply{}, "", true},
		{"that_cannot_be_read_is_an_error", testutil.Reply{ExitCode: 128, Stderr: "no route"}, "", true},
	} {
		t.Run("AW-65_the_remote_head_"+tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			r.Expect(git("ls-remote", "origin", "refs/heads/"+branchA1), tc.reply)
			got, err := GitBranchWork{Runner: r}.RemoteHead(t.Context(), treeA1, branchA1)
			r.Done()
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("RemoteHead = %q, %v; want %q, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// see SCENARIOS GH-100
func TestGH100ReportPushReadFaults(t *testing.T) {
	st := openStore(t)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	p, run := config.Project{Name: projAlpha}, model.Run{ID: "r1", TaskID: "a1"}
	s := &Scheduler{d: Deps{Store: st, Branches: &fakeBranchWork{}}}
	if _, err := s.reportPushOf(t.Context(), p, run); err == nil {
		t.Error("GH-100: reportPushOf on a closed store = nil, want an error, never nothing unpushed")
	}
	g, host := newUnitGate(t, Deps{Store: st})
	for _, cause := range []error{errors.New(badRevision), refusedPush(pushRefused)} {
		err := g.headAnswered(t.Context(), p, run, 42, "#42", headAnswer{pushErr: cause})
		if err == nil || len(host.asked) != 0 {
			t.Errorf("GH-100: %v on a closed store = %v, asked %q; want an error and no question", cause, err, host.asked)
		}
	}
}
