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
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
)

// The heads and the refused push of the unpushed-commit tests.
const (
	headOld     = "head1"
	headNewer   = "head3"
	pushRefused = "git push: rejected (non-fast-forward)"
	badRevision = "git rev-list: bad revision"
)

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

	for _, tc := range []struct{ name, cause string }{
		{"a_refused_push", pushRefused},
		{"an_unreadable_scan", badRevision},
	} {
		t.Run("GH-100_"+tc.name+"_starts_no_gate_and_asks_once_with_the_git_error", func(t *testing.T) {
			r, bw := unpushedRig(t, greenPR())
			bw.pushErr = errors.New(tc.cause)
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			q := r.stuckQuestion("a1")
			if !strings.Contains(q.Question, UnpushedDetail+"#42: "+tc.cause) {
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
		bw.pushErr = errors.New(pushRefused)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		q := r.stuckQuestion("a1")
		if got := q.Options[q.Recommended].Label; got != owner.StuckRetryGate {
			t.Errorf("recommended %q, want %q", got, owner.StuckRetryGate)
		}
		bw.mu.Lock()
		bw.pushErr, bw.tip = nil, headSecond
		bw.mu.Unlock()
		r.f.answer(headed(greenPR(), headSecond))
		answer(t, r.owner(), "a1", q, strconv.Itoa(q.Recommended+1))
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(bw.pushScans()); got != 2 {
			t.Errorf("scans = %d, want one per head check", got)
		}
		if d := cmp.Diff(startedOn(headSecond), r.events("a1", model.EventGateStarted)); d != "" {
			t.Errorf("gate starts (-want +got):\n%s", d)
		}
	})

	for _, tc := range []struct {
		name string
		err  error
	}{{"after_the_push", nil}, {"with_the_push_refused", errors.New(pushRefused)}} {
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
	for _, tc := range []struct {
		name    string
		steps   []step
		head    string
		wantErr bool
	}{
		{"commits_are_pushed_and_the_new_head_is_returned", []step{{count, testutil.Reply{Stdout: "2\n"}},
			{revParse, testutil.Reply{Stdout: headSecond + "\n"}}, {push, testutil.Reply{}}}, headSecond, false},
		{"nothing_unpushed_pushes_nothing", []step{{count, testutil.Reply{Stdout: "0\n"}}}, "", false},
		{"a_failed_scan_is_an_error", []step{{count, testutil.Reply{ExitCode: 128, Stderr: badRevision}}}, "", true},
		{"a_garbled_scan_is_an_error", []step{{count, testutil.Reply{Stdout: "x\n"}}}, "", true},
		{"an_unreadable_head_is_an_error", []step{{count, testutil.Reply{Stdout: "1\n"}},
			{revParse, testutil.Reply{ExitCode: 128, Stderr: badRevision}}}, "", true},
		{"a_refused_push_is_an_error", []step{{count, testutil.Reply{Stdout: "1\n"}},
			{revParse, testutil.Reply{Stdout: headSecond + "\n"}},
			{push, testutil.Reply{ExitCode: 1, Stderr: pushRefused}}}, "", true},
	} {
		t.Run("GH-100_"+tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			for _, s := range tc.steps {
				r.Expect(s.argv, s.reply)
			}
			head, pushed, err := GitBranchWork{Runner: r}.PushUnpushed(t.Context(), treeA1, branchA1)
			r.Done()
			if head != tc.head || pushed != (tc.head != "") || (err != nil) != tc.wantErr {
				t.Errorf("PushUnpushed = %q, %v, %v; want %q, error %v", head, pushed, err, tc.head, tc.wantErr)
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
	if err := g.unpushedLeft(t.Context(), p, run, "#42", errors.New(pushRefused)); err == nil || len(host.asked) != 0 {
		t.Errorf("GH-100: unpushedLeft on a closed store = %v, asked %q; want an error and no question", err, host.asked)
	}
}
