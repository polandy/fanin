package sched

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// storedLease is the stored lease of kind of task id; the test fails without one.
func (h *harness) storedLease(id model.TaskID, kind model.LeaseKind) store.Lease {
	h.t.Helper()
	ls, err := h.st.Leases(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, l := range ls {
		if l.TaskID == id && l.Kind == kind {
			return l
		}
	}
	h.t.Fatalf("no %s lease of %s in %+v", kind, id, ls)
	return store.Lease{}
}

// writeResult writes body to path, as a finished activity leaves its result file.
func writeResult(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// reviewCutByStop starts a review of headFirst, stops fanind while it runs and returns the run and its lease.
func reviewCutByStop(t *testing.T, posts ...forge.PR) (*mergeRig, *fakeReviewer, model.Run, store.Lease) {
	t.Helper()
	r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), posts...)
	rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
	t.Cleanup(func() { close(rv.hold) })
	r.start()
	run := r.startPR("a1", "")
	r.report(run, donePR)
	r.await(rv.held)
	r.stop()
	l := r.storedLease("a1", model.LeaseReview)
	want := filepath.Join(r.files.RunDir(run.ID), "review-"+headFirst+".json")
	if l.Result != want {
		t.Fatalf("review lease result = %q, want %q", l.Result, want)
	}
	return r, rv, run, l
}

// see SCENARIOS RP-21, RP-22, RP-23
func TestRestartReviewResult(t *testing.T) {
	parallel(t)
	t.Run("RP-21_a_finished_review_result_is_applied_once_without_a_second_review", func(t *testing.T) {
		r, rv, run, l := reviewCutByStop(t, forge.PR{})
		writeResult(t, l.Result, `{"run_id":"`+string(run.ID)+`","pr":42,"head":"`+headFirst+
			`","verdict":"ready","blockers":null}`)
		r.f.answer(greenAt(headFirst))
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if n := len(r.events("a1", model.EventReviewResult)); n != 1 {
			t.Errorf("review_result events = %d, want 1", n)
		}
		if got := rv.clearedAt(); len(got) != 0 {
			t.Errorf("worktrees cleared = %v, want none for a finished review", got)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-21_a_posted_review_leaves_its_verdict_in_the_result_file", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		rv.reading = ReviewReading{Kind: model.ReviewNewPart, Earlier: headPushed, Decisions: "k1", Base: baseMain,
			MergeBase: headPushed}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		out, err := readReviewResult(filepath.Join(r.files.RunDir(run.ID), "review-"+headFirst+".json"), run, prNumber, headFirst)
		if err != nil || out.Verdict != model.ReviewReady || out.Head != headFirst || out.Reading != rv.reading {
			t.Errorf("result file = %+v, %v; want ready on %s with reading %+v (OC-88)", out, err, headFirst, rv.reading)
		}
	})

	t.Run("RP-22_a_review_cut_off_runs_again_after_its_worktree_is_cleared_and_ends_with_one_verdict", func(t *testing.T) {
		r, rv, _, _ := reviewCutByStop(t, forge.PR{}, greenAt(headFirst))
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst, headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]int{1}, rv.clearedAt()); diff != "" {
			t.Errorf("worktree of #42 cleared after n reviews (-want +got):\n%s", diff)
		}
		if n := len(r.events("a1", model.EventReviewResult)); n != 1 {
			t.Errorf("review_result events = %d, want 1", n)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-23_a_malformed_review_result_is_no_verdict_and_the_review_runs_again", func(t *testing.T) {
		cases := []struct{ name, body string }{
			{"not json", `{"verdict":"ready"`},
			{"another head", `{"pr":42,"head":"` + headPushed + `","verdict":"ready","blockers":null}`},
			{"unknown verdict", `{"pr":42,"head":"` + headFirst + `","verdict":"maybe","blockers":null}`},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r, rv, _, l := reviewCutByStop(t, forge.PR{}, greenAt(headFirst))
				writeResult(t, l.Result, c.body)
				r.restartWith(func(*fakeRuntime) {})
				r.until(r.taskIn("a1", model.TaskDone))
				failed := r.events("a1", model.EventReviewFailed)
				if len(failed) != 1 || !strings.Contains(failed[0], ReviewResultUnreadable) {
					t.Errorf("review_failed events = %q, want one naming %q", failed, ReviewResultUnreadable)
				}
				if diff := cmp.Diff([]string{headFirst, headFirst}, rv.reviewed()); diff != "" {
					t.Errorf("reviewed heads (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff([]int{1}, rv.clearedAt()); diff != "" {
					t.Errorf("worktree of #42 cleared after n reviews (-want +got):\n%s", diff)
				}
				if n := len(r.events("a1", model.EventReviewResult)); n != 1 {
					t.Errorf("review_result events = %d, want 1, from the second review", n)
				}
			})
		}
	})
}

// hookCutByStop merges a1, stops fanind while its hook runs and returns the merged run and the merge lease.
func hookCutByStop(t *testing.T) (*mergeRig, model.Run, store.Lease) {
	t.Helper()
	return hookCutByStopWith(t, mergeConfig())
}

// hookCutByStopWith is hookCutByStop under cfg.
func hookCutByStopWith(t *testing.T, cfg config.Config) (*mergeRig, model.Run, store.Lease) {
	t.Helper()
	r := newMergeRig(t, cfg)
	r.blockHook()
	r.start()
	run := r.ready("a1", prNumber)
	r.goMerge("a1")
	r.await(r.hr.in)
	r.stop()
	l := r.storedLease("a1", model.LeaseMerge)
	want := filepath.Join(r.files.RunDir(run.ID), "hook-42.json")
	if l.Result != want {
		t.Fatalf("merge lease result = %q, want %q", l.Result, want)
	}
	return r, run, l
}

// see SCENARIOS RP-24, RP-25
func TestRestartHookResult(t *testing.T) {
	parallel(t)
	t.Run("RP-24_a_hook_that_finished_before_the_stop_is_recorded_once", func(t *testing.T) {
		cases := []struct {
			name, body string
			end        model.EventType
			holds      int
			want       func(hold string) string
		}{
			{"exit 0", `{"exit_code":0,"finished_at":"2026-12-06T09:00:00Z"}`, model.EventHookFinished, 0,
				func(string) string { return MergedDetail + "#42" }},
			{"exit 1", `{"exit_code":1,"finished_at":"2026-12-06T09:00:00Z","last_line":"boom"}`,
				model.EventHookFailed, 1, func(hold string) string {
					return MergeErrorDetail + "#42: post-merge hook failed: boom; merging held for all slots " +
						"until 'fanin hold lift " + hold + "'"
				}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r, _, l := hookCutByStop(t)
				writeResult(t, l.Result, c.body)
				r.restartWith(func(*fakeRuntime) {})
				r.until(r.taskIn("a1", model.TaskDone))
				hs := r.holds()
				if len(hs) != c.holds {
					t.Fatalf("holds = %+v, want %d", hs, c.holds)
				}
				hold := ""
				if c.holds > 0 {
					hold = hs[0].ID
					if hs[0].Reason != hook.FailedPrefix+"boom" {
						t.Errorf("hold reason = %q, want %q", hs[0].Reason, hook.FailedPrefix+"boom")
					}
				}
				if got, want := r.lastDetail("a1"), c.want(hold); got != want {
					t.Errorf("detail = %q, want %q", got, want)
				}
				if n := len(r.events("a1", c.end)); n != 1 {
					t.Errorf("%s events = %d, want 1", c.end, n)
				}
				if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
					t.Errorf("merges and hooks (-want +got):\n%s", diff)
				}
			})
		}
	})

	t.Run("RP-25_a_hook_cut_off_without_a_result_keeps_the_unknown_state_hold", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Hook.Retry = false
		r, _, l := hookCutByStopWith(t, cfg)
		if _, err := os.Stat(l.Result); !os.IsNotExist(err) {
			t.Fatalf("hook result file stat = %v, want none for a cut-off hook", err)
		}
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Reason != hook.RunningReason(prNumber) {
			t.Fatalf("holds = %+v, want the running hold kept", hs)
		}
		want := MergeErrorDetail + "#42: " + HookCutOffLine + "; merging held for all slots until 'fanin hold lift " +
			hs[0].ID + "'"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("detail = %q, want %q", got, want)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges and hooks (-want +got):\n%s", diff)
		}
	})
}

// retryConfig is mergeConfig with hook.retry on, the schema default.
func retryConfig() config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Hook.Retry = true
	return cfg
}

// unblockHook lets the next hook runs end at once.
func (r *mergeRig) unblockHook() {
	r.hr.mu.Lock()
	defer r.hr.mu.Unlock()
	r.hr.hold = nil
}

// hookEnv lists the value of key in each hook run.
func (r *mergeRig) hookEnv(key string) []string {
	var out []string
	for _, c := range r.hr.calls() {
		out = append(out, envOf(c, key))
	}
	return out
}

// see SCENARIOS RP-26, MG-21
func TestRestartHookRetry(t *testing.T) {
	parallel(t)
	t.Run("RP-26_a_cut_hook_runs_once_more_with_attempt_2_and_the_same_run_id", func(t *testing.T) {
		r, _, _ := hookCutByStopWith(t, retryConfig())
		r.unblockHook()
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{"a1-abc123", "a1-abc123"}, r.hookEnv(hook.EnvHookRunID)); diff != "" {
			t.Errorf("hook run ids (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"1", "2"}, r.hookEnv(hook.EnvHookAttempt)); diff != "" {
			t.Errorf("hook attempts (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{headFirst, headFirst}, r.hookEnv(hook.EnvMergeSHA)); diff != "" {
			t.Errorf("hook merge shas (-want +got):\n%s", diff)
		}
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want the running hold lifted", hs)
		}
		if got, want := r.lastDetail("a1"), MergedDetail+"#42"; got != want {
			t.Errorf("detail = %q, want %q", got, want)
		}
		if n := len(r.events("a1", model.EventHookFinished)); n != 1 {
			t.Errorf("hook_finished events = %d, want 1", n)
		}
		if diff := cmp.Diff([]string{merged42, hooked42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges and hooks (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-26_a_second_cut_ends_in_the_unknown_state_hold", func(t *testing.T) {
		r, _, _ := hookCutByStopWith(t, retryConfig())
		r.restartWith(func(*fakeRuntime) {})
		r.await(r.hr.in)
		r.stop()
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Reason != hook.RunningReason(prNumber) {
			t.Fatalf("holds = %+v, want the running hold kept", hs)
		}
		want := MergeErrorDetail + "#42: " + HookCutOffLine + "; merging held for all slots until 'fanin hold lift " +
			hs[0].ID + "'"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("detail = %q, want %q", got, want)
		}
		if diff := cmp.Diff([]string{"1", "2"}, r.hookEnv(hook.EnvHookAttempt)); diff != "" {
			t.Errorf("hook attempts (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-26_a_failed_attempt_2_keeps_the_hold_with_its_last_line", func(t *testing.T) {
		r, _, _ := hookCutByStopWith(t, retryConfig())
		r.unblockHook()
		r.hr.set(errMerge)
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Reason != hook.FailedPrefix+hookLast {
			t.Fatalf("holds = %+v, want one hold %q", hs, hook.FailedPrefix+hookLast)
		}
		want := MergeErrorDetail + "#42: post-merge hook failed: " + hookLast +
			"; merging held for all slots until 'fanin hold lift " + hs[0].ID + "'"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("detail = %q, want %q", got, want)
		}
		if diff := cmp.Diff([]string{"1", "2"}, r.hookEnv(hook.EnvHookAttempt)); diff != "" {
			t.Errorf("hook attempts (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-26_hook_retry_false_keeps_the_hold_and_runs_no_second_attempt", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Hook.Retry = false
		r, _, _ := hookCutByStopWith(t, cfg)
		r.unblockHook()
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if hs := r.holds(); len(hs) != 1 || hs[0].Reason != hook.RunningReason(prNumber) {
			t.Errorf("holds = %+v, want the running hold kept", hs)
		}
		if n := len(r.hr.calls()); n != 1 {
			t.Errorf("hook runs = %d, want 1", n)
		}
	})
}
