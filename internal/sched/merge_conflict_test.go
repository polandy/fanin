package sched

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

func conflictRig(t *testing.T, runs int) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Merge.ConflictRuns = runs
	r := prRig(t, cfg, greenPR(), greenPR())
	r.withOwner()
	return r
}

func TestMergeNotMergeable(t *testing.T) {
	parallel(t)
	notMergeable := fmt.Errorf("%w: the merge commit cannot be cleanly created", forge.ErrNotMergeable)

	t.Run("MG-23_a_not_mergeable_merge_starts_a_fresh_run_without_asking_the_owner", func(t *testing.T) {
		r := conflictRig(t, 2)
		r.m.first = notMergeable
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := r.run(RunID("a1", 1)).State; got != model.RunCanceled {
			t.Errorf("run 1 = %s, want %s", got, model.RunCanceled)
		}
		got := r.events("a1", model.EventTaskResumed)
		if len(got) != 1 || !strings.Contains(got[0], ConflictRunDetail) {
			t.Errorf("task_resumed = %q, want one naming the conflict (%q)", got, ConflictRunDetail)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
	})

	t.Run("MG-23_after_the_conflict_runs_the_owner_is_asked_and_resume_is_recommended", func(t *testing.T) {
		r := conflictRig(t, 1)
		r.m.err = notMergeable
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		run2 := RunID("a1", 2)
		r.until(r.runIn(run2, model.RunWorking))
		r.report(r.run(run2), donePR)
		r.until(func() bool { return len(r.events("a1", model.EventGateVerdict)) >= 2 })
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		q := r.stuckQuestion("a1")
		if got, want := labels(q), []string{owner.StuckResume, owner.StuckMarkDone, owner.StuckCancel}; !slices.Equal(got, want) {
			t.Errorf("options = %q, want %q", got, want)
		}
		if q.Options[q.Recommended].Label != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", q.Options[q.Recommended].Label, owner.StuckResume)
		}
		if got := r.events("a1", model.EventTaskResumed); len(got) != 1 {
			t.Errorf("task_resumed = %q, want exactly the one conflict run", got)
		}
		if got := r.lastDetail("a1"); strings.Contains(got, "gh auth") {
			t.Errorf("task detail = %q, want no auth hint for a conflict", got)
		}
	})

	t.Run("MG-23_without_conflict_runs_the_owner_is_asked_at_once", func(t *testing.T) {
		r := conflictRig(t, 0)
		r.m.err = notMergeable
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if q := r.stuckQuestion("a1"); q.Options[q.Recommended].Label != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", q.Options[q.Recommended].Label, owner.StuckResume)
		}
		if got := r.events("a1", model.EventTaskResumed); len(got) != 0 {
			t.Errorf("task_resumed = %q, want none", got)
		}
	})

	t.Run("MG-23_an_auth_failure_still_asks_the_owner_with_the_auth_hint", func(t *testing.T) {
		r := conflictRig(t, 2)
		r.m.err = fmt.Errorf("%w: gh pr merge: exit 1: HTTP 401; check that gh is authenticated (gh auth status)",
			forge.ErrAuth)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, "gh auth status") {
			t.Errorf("task detail = %q, want the auth hint", got)
		}
		if got := r.events("a1", model.EventTaskResumed); len(got) != 0 {
			t.Errorf("task_resumed = %q, want none for an auth failure", got)
		}
		_ = r.stuckQuestion("a1")
	})
}

func TestMergeNotMergeableUnreadableStore(t *testing.T) {
	parallel(t)
	t.Run("MG-23_an_unreadable_store_is_an_error_never_a_conflict_run", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		s := &Scheduler{d: Deps{Store: h.st}}
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		j := mergeJob{p: config.Project{Name: projAlpha}, run: model.Run{TaskID: "a1"}}
		if err := s.conflictRun(t.Context(), j, "detail"); err == nil {
			t.Error("conflictRun on a closed store = nil, want an error")
		}
	})
}
