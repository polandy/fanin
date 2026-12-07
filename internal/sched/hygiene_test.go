package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

const (
	badTitle = "Add the widget"
	oldSHA   = "0ld5ha"
)

var errPush = errors.New("remote: protected branch")

// fakeHygiene records the heads it was asked to tidy and answers rep, or err.
type fakeHygiene struct {
	mu    sync.Mutex
	heads []forge.PR
	rep   hygiene.Report
	err   error
	// errs answer the first calls in turn, before err.
	errs []error
	// reps answer the first calls in turn, before rep.
	reps []hygiene.Report
}

func (f *fakeHygiene) Tidy(_ context.Context, _ config.Project, _ model.Task, head forge.PR) (hygiene.Report, error) {
	offLoop("Hygiene.Tidy")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads = append(f.heads, head)
	if len(f.reps) > 0 {
		rep := f.reps[0]
		f.reps = f.reps[1:]
		return rep, nil
	}
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return f.rep, err
	}
	return f.rep, f.err
}

func (f *fakeHygiene) tidied() []forge.PR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]forge.PR(nil), f.heads...)
}

// badHead is a green PR whose title fails the conventional pattern and whose head is the old SHA.
func badHead() forge.PR {
	pr := greenPR()
	pr.Title, pr.HeadSHA = badTitle, oldSHA
	return pr
}

func TestPRHygiene(t *testing.T) {
	t.Run("PH-1_a_bad_title_is_repaired_before_the_gate_and_the_PR_merges_without_a_nudge", func(t *testing.T) {
		r := prRig(t, mergeConfig(), badHead(), greenPR())
		hy := &fakeHygiene{rep: hygiene.Report{Title: "feat: add the widget"}}
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := hy.tidied(); len(got) != 1 || got[0].Title != badTitle {
			t.Errorf("tidied heads = %v, want the one head with the bad title", got)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
	})

	t.Run("PH-2_a_merged_base_moves_the_head_and_the_scope_and_gate_see_the_new_one", func(t *testing.T) {
		r := prRig(t, mergeConfig(), badHead(), greenPR())
		sc := &fakeScopes{state: forge.StatusSuccess}
		r.scopes = sc
		r.hygiene = &fakeHygiene{rep: hygiene.Report{Merged: true}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]scopeCall{{PR: prNumber, Head: greenPR().HeadSHA}}, sc.posted()); diff != "" {
			t.Errorf("scope posts (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
	})

	t.Run("PH-3_a_conflict_hygiene_could_not_merge_still_nudges_the_worker", func(t *testing.T) {
		r := prRig(t, mergeConfig(), conflictPR(), greenPR())
		hy := &fakeHygiene{rep: hygiene.Report{Conflict: true}}
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		if !strings.Contains(text, "origin/main") || !strings.Contains(text, "CONFLICTING") {
			t.Errorf("conflict nudge = %q, want merge origin/main and the reason", text)
		}
		if diff := cmp.Diff([]string{string(prompt.NudgeConflict)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
	})

	t.Run("PH-4_a_failed_push_asks_the_owner_once_and_never_gates_or_retries", func(t *testing.T) {
		r := prRig(t, mergeConfig(), badHead())
		hy := &fakeHygiene{err: errors.Join(hygiene.ErrPush, errPush)}
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, HygieneFailedDetail+"#42: ") ||
			!strings.Contains(got, errPush.Error()) {
			t.Errorf("task detail = %q, want the hygiene failure with the push error", got)
		}
		r.noMerge()
		if got := hy.tidied(); len(got) != 1 {
			t.Errorf("tidy calls = %d, want 1", len(got))
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		if n := r.f.prReads(); n != 2 {
			t.Errorf("PR reads = %d, want the head read and the state read after the failure", n)
		}
	})

	errFetch := errors.New("fatal: couldn't find remote ref fix/a1")

	t.Run("PH-8_a_failed_fetch_of_a_PR_merged_outside_fanind_ends_merged_and_runs_the_hook_once", func(t *testing.T) {
		merged := greenPR()
		merged.State, merged.HeadSHA = forge.StateMerged, "m3rg3d"
		r := prRig(t, mergeConfig(), badHead(), merged)
		hy := &fakeHygiene{err: errFetch}
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, MergedOutsideDetail) {
			t.Errorf("task detail = %q, want %q...", got, MergedOutsideDetail)
		}
		evs := r.events("a1", model.EventMerged)
		if diff := cmp.Diff([]string{MergedOutsideDetail + "42"}, evs); diff != "" {
			t.Errorf("merged events (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{hooked42}, r.log.all()); diff != "" {
			t.Errorf("merge log, the hook once and no merge (-want +got):\n%s", diff)
		}
		if got := r.run(run.ID).State; got != model.RunSucceeded {
			t.Errorf("run state = %s, want %s", got, model.RunSucceeded)
		}
		if got := hy.tidied(); len(got) != 1 {
			t.Errorf("tidy calls = %d, want 1", len(got))
		}
	})

	t.Run("PH-8_a_failed_fetch_of_a_PR_closed_unmerged_still_asks_the_owner", func(t *testing.T) {
		closed := greenPR()
		closed.State = forge.StateClosed
		r := prRig(t, mergeConfig(), badHead(), closed)
		r.hygiene = &fakeHygiene{err: errFetch}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, HygieneFailedDetail+"#42: ") ||
			!strings.Contains(got, errFetch.Error()) {
			t.Errorf("task detail = %q, want the hygiene failure with the fetch error", got)
		}
		if n := r.events("a1", model.EventMerged); len(n) != 0 {
			t.Errorf("merged events = %q, want none", n)
		}
		r.noMerge()
	})
}

const titleRule = "pr title must match ^feat: .+ \\(#\\d+\\)$; set it to \"feat: add the widget (#42)\""

func TestPRRuleNudge(t *testing.T) {
	t.Run("PH-10_a_title_or_trailer_violation_nudges_before_the_gate_and_counts_no_fix_round", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR(), greenPR())
		hy := &fakeHygiene{reps: []hygiene.Report{{Violations: []string{titleRule}}}}
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		if !strings.Contains(text, titleRule) {
			t.Errorf("nudge = %q, want the exact correction %q", text, titleRule)
		}
		if diff := cmp.Diff([]string{string(prompt.NudgeHygiene)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		if v := r.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("gate verdicts = %q, want none before the correction", v)
		}
		if got := r.run(run.ID).Budget.FixRounds; got != 0 {
			t.Errorf("fix rounds = %d, want 0: a hygiene nudge is no fix round", got)
		}
		r.noMerge()
	})

	t.Run("PH-11_a_clean_head_gates_and_merges_after_the_correction", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR(), greenPR(), greenPR())
		r.hygiene = &fakeHygiene{reps: []hygiene.Report{{Violations: []string{titleRule}}}}
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.run(run.ID).Budget.FixRounds; got != 0 {
			t.Errorf("fix rounds = %d, want 0", got)
		}
	})

	t.Run("PH-11_a_clean_head_never_nudges", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.hygiene = &fakeHygiene{}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
	})

	t.Run("PH-12_a_head_that_stays_in_violation_is_gated_after_the_nudge_limit", func(t *testing.T) {
		bad := hygiene.Report{Violations: []string{titleRule}}
		reps := make([]hygiene.Report, 0, RuleNudges)
		for range RuleNudges {
			reps = append(reps, bad)
		}
		r := prRig(t, mergeConfig(), slices.Repeat([]forge.PR{greenPR()}, 2*RuleNudges+2)...)
		r.hygiene = &fakeHygiene{reps: reps, rep: bad}
		r.start()
		run := r.startPR("a1", "")
		for i := 1; i <= RuleNudges; i++ {
			r.redRound(run, i)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})
}
