package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	adrEarly = "docs/dev/adr/0007-early.md"
	adrLater = "docs/dev/adr/0007-later.md"
	adrBase  = "docs/dev/adr/0009-base.md"
	sharedGo = "internal/x/shared.go"
)

// fakeClashes answers the added files per PR and the base files, records the statuses posted and counts the reads.
type fakeClashes struct {
	mu    sync.Mutex
	added map[int][]string
	base  []string
	posts []clashPost
	reads map[int]int
	// fail is the error AddedFiles answers when set.
	fail error
	// baseFail is the error BaseFiles answers when set.
	baseFail error
	// lateReads makes clashRig hold the reads through late, which runs in each AddedFiles call before it answers.
	lateReads bool
	late      func()
}

type clashPost struct {
	pr    int
	head  string
	state forge.StatusState
	desc  string
}

func (f *fakeClashes) AddedFiles(_ context.Context, _ config.Project, pr int) ([]string, error) {
	offLoop("Clashes.AddedFiles")
	f.mu.Lock()
	late := f.late
	f.mu.Unlock()
	if late != nil {
		late()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads == nil {
		f.reads = map[int]int{}
	}
	f.reads[pr]++
	return f.added[pr], f.fail
}

func (f *fakeClashes) BaseFiles(context.Context, config.Project) ([]string, error) {
	offLoop("Clashes.BaseFiles")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.base, f.baseFail
}

func (f *fakeClashes) PostClash(_ context.Context, _ config.Project, pr int, head string, state forge.StatusState,
	desc string) error {
	offLoop("Clashes.PostClash")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posts = append(f.posts, clashPost{pr, head, state, desc})
	return nil
}

func (f *fakeClashes) set(pr int, files ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added[pr] = files
}

func (f *fakeClashes) readCount(pr int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[pr]
}

func (f *fakeClashes) statuses() []clashPost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.posts)
}

// clashRig has two gating tasks a1 (PR 42) and a2 (PR 43); fc answers what each PR adds, empty until a test sets it.
func clashRig(t *testing.T, fc *fakeClashes) (*mergeRig, []model.Run) {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	r.clashes = fc
	if fc.lateReads {
		fc.late = r.late
	}
	r.start()
	runs := r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
	r.noBackground() // the background gate-time reads end before a test sets the clashing files
	return r, runs
}

// lateRig has a2's PR 43 gated first; fc then answers the clashing files and a1 reports PR 42, so a1's gate finds a2
// the later PR. a2's run is working again when working is set, else it stays reported.
func lateRig(t *testing.T, fc *fakeClashes, working bool, files [2]string) (*mergeRig, model.Run, model.Run) {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	r.clashes = fc
	r.start()
	first, second := r.startAnalysis("a1"), r.startAnalysis("a2")
	r.report(second, model.Result{Kind: model.ResultDonePR, PR: prSecond})
	r.until(r.hasEvent("a2", model.EventGateVerdict))
	if working {
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, second.ID, model.RunWorking, "fixing"); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "a2", model.TaskRunning, "fixing"); err != nil {
				return err
			}
			return armTimers(ctx, tx, r.cfg.Projects[0], "a2", r.clk.Now(), TimerStall, TimerTimeout)
		})
	}
	fc.set(prNumber, files[0])
	fc.set(prSecond, files[1])
	r.report(first, model.Result{Kind: model.ResultDonePR, PR: prNumber})
	return r, first, second
}

// handedOver waits for a2's second run and returns the prompt it started with.
func (r *mergeRig) handedOver() string {
	r.t.Helper()
	r.until(func() bool {
		r.rt.mu.Lock()
		defer r.rt.mu.Unlock()
		return slices.ContainsFunc(r.rt.specs, func(sp runtime.RunSpec) bool { return sp.RunID == RunID("a2", 2) })
	})
	r.rt.mu.Lock()
	defer r.rt.mu.Unlock()
	return r.rt.specs[len(r.rt.specs)-1].Prompt
}

func newFakeClashes(base ...string) *fakeClashes {
	return &fakeClashes{added: map[int][]string{}, base: base}
}

// told reports whether agent got a prompt containing every part.
func (h *harness) told(agent string, parts ...string) func() bool {
	return func() bool {
		return slices.ContainsFunc(h.rt.sent(agent), func(text string) bool {
			return !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(text, p) })
		})
	}
}

func TestClashNumber(t *testing.T) {
	parallel(t)
	t.Run("CH-32 CH-35 the_later_PR_yields_and_its_live_worker_is_told_the_next_free_number", func(t *testing.T) {
		fc := newFakeClashes(adrBase)
		r, first, second := lateRig(t, fc, true, [2]string{adrEarly, adrLater})
		r.until(r.told(second.Worker.Agent, "#42", "a1", "0007", "0010"))
		r.quiet()
		if got := r.rt.sent(first.Worker.Agent); len(got) != 0 {
			t.Errorf("the earlier task a1 got %q, want no note", got)
		}
		if got := r.events("a2", model.EventWorkerNudged); len(got) != 1 || got[0] != string(prompt.NudgeClash) {
			t.Errorf("a2 nudges = %q, want one %s (CH-35)", got, prompt.NudgeClash)
		}
		if got := r.events("a1", model.EventClashDetected); len(got) != 0 {
			t.Errorf("clash events of the keeping task a1 = %q, want none", got)
		}
	})

	t.Run("CH-31_the_same_number_in_a_series_is_a_clash_for_different_names", func(t *testing.T) {
		fc := newFakeClashes()
		r, _, second := lateRig(t, fc, true, [2]string{adrEarly, adrLater})
		r.until(r.told(second.Worker.Agent, "0007", adrLater))
	})

	t.Run("CH-30_a_path_both_add_is_a_clash_and_the_note_names_the_path", func(t *testing.T) {
		fc := newFakeClashes()
		r, _, second := lateRig(t, fc, true, [2]string{sharedGo, sharedGo})
		r.until(r.told(second.Worker.Agent, "#42", sharedGo))
	})

	t.Run("CH-33_a_file_one_PR_only_modifies_is_no_clash", func(t *testing.T) {
		fc := newFakeClashes()
		r, runs := clashRig(t, fc)
		fc.set(prNumber, sharedGo, adrEarly)
		r.armGateTimer("a2")
		r.until(func() bool { return fc.readCount(prNumber) > 0 && fc.readCount(prSecond) > 0 })
		r.quiet()
		for _, run := range runs {
			if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
				t.Errorf("%s got %q, want no note", run.TaskID, got)
			}
			if got := r.events(run.TaskID, model.EventClashDetected); len(got) != 0 {
				t.Errorf("%s clash events = %q, want none", run.TaskID, got)
			}
		}
	})

	t.Run("CH-34_CH-46_a_clash_seen_again_is_one_event_and_a_repeat_report_gets_one_more_note", func(t *testing.T) {
		fc := newFakeClashes()
		r, _, second := lateRig(t, fc, true, [2]string{adrEarly, adrLater})
		r.until(r.told(second.Worker.Agent, "0008"))
		before := fc.readCount(prNumber)
		r.report(second, model.Result{Kind: model.ResultDonePR, PR: prSecond})
		r.until(func() bool { return fc.readCount(prNumber) > before })
		r.until(func() bool { return len(r.rt.sent(second.Worker.Agent)) == 2 })
		r.quiet()
		if got := r.events("a2", model.EventClashDetected); len(got) != 1 {
			t.Errorf("clash events = %q, want one for the pair and slot", got)
		}
		if got := r.rt.sent(second.Worker.Agent); len(got) != 2 {
			t.Errorf("notes = %d, want the first and the one for the repeat report", len(got))
		}
	})
}

func TestClashFinishedRun(t *testing.T) {
	parallel(t)
	t.Run("CH-36_a_finished_run_gets_the_note_in_the_next_runs_prompt", func(t *testing.T) {
		fc := newFakeClashes()
		r, _, _ := lateRig(t, fc, false, [2]string{adrEarly, adrLater})
		got := r.handedOver()
		if !strings.Contains(got, "#42") || !strings.Contains(got, "0008") {
			t.Errorf("next run prompt = %q, want the clash note naming #42 and 0008", got)
		}
		if got := r.events("a2", model.EventClashDetected); len(got) != 1 {
			t.Errorf("clash events = %q, want one", got)
		}
	})
}

func TestClashNotDelivered(t *testing.T) {
	parallel(t)
	t.Run("CH-35_a_note_for_a_run_that_is_neither_live_nor_reported_is_logged_and_not_delivered", func(t *testing.T) {
		r, runs := clashRig(t, newFakeClashes())
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, runs[1].ID, model.RunCanceled, "gone")
		})
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.clashNudge(ctx, r.alpha(), "a2", clashNote{}) })
		if err != nil {
			t.Fatalf("clashNudge = %v, want nil", err)
		}
		if !r.logged("clash note not delivered")() {
			t.Errorf("log lacks the not-delivered warning")
		}
		if got := r.rt.sent(runs[1].Worker.Agent); len(got) != 0 {
			t.Errorf("notes = %d, want none", len(got))
		}
	})
}

func TestClashMergeBackstop(t *testing.T) {
	parallel(t)
	t.Run("CH-37_a_merge_that_would_clash_goes_red_and_merges_nothing", func(t *testing.T) {
		fc := newFakeClashes()
		fc.lateReads = true
		r, _ := clashRig(t, fc)
		fc.set(prNumber, adrEarly)
		fc.set(prSecond, adrLater)
		r.movedOn()
		r.goMerge("a2")
		var failed clashPost
		r.until(func() bool {
			for _, p := range fc.statuses() {
				if p.state == forge.StatusFailure {
					failed = p
					return true
				}
			}
			return false
		})
		got := r.handedOver()
		if !strings.Contains(got, "#42") || !strings.Contains(got, "0007") {
			t.Errorf("next run prompt = %q, want the clash note", got)
		}
		if failed.pr != prSecond || failed.head == "" || !strings.Contains(failed.desc, "#42") {
			t.Errorf("clash status = %+v, want a failure on #43 naming #42", failed)
		}
		if slices.Contains(r.log.all(), merged43) {
			t.Errorf("merge log = %v, want no merge of #43", r.log.all())
		}
	})

	t.Run("CH-37_without_a_clash_the_status_is_success_and_the_PR_merges", func(t *testing.T) {
		fc := newFakeClashes()
		r, _ := clashRig(t, fc)
		r.goMerge("a2")
		r.until(r.taskIn("a2", model.TaskDone))
		got := fc.statuses()
		if len(got) == 0 || got[len(got)-1].state != forge.StatusSuccess || got[len(got)-1].pr != prSecond {
			t.Errorf("clash statuses = %+v, want a success on #43", got)
		}
		if !slices.Contains(r.log.all(), merged43) {
			t.Errorf("merge log = %v, want the merge of #43", r.log.all())
		}
	})
}

const (
	migBase  = "store/migrations/0067_base.sql"
	migEarly = "store/migrations/0068_early.sql"
	migLater = "store/migrations/0068_later.sql"
)

// addBase adds a file to what the base branch has.
func (f *fakeClashes) addBase(files ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.base = append(f.base, files...)
}

func TestClashGaplessWait(t *testing.T) {
	parallel(t)
	t.Run("CH-45_the_later_PR_of_a_gapless_series_parks_without_a_question_and_resumes_after_the_earlier_merge",
		func(t *testing.T) {
			fc := newFakeClashes(migBase)
			r, runs := clashRig(t, fc)
			fc.set(prNumber, migEarly)
			fc.set(prSecond, migLater)
			r.goMerge("a2")
			r.until(func() bool {
				return slices.ContainsFunc(r.events("a2", model.EventMergeHeld), func(d string) bool {
					return strings.Contains(d, "waits for PR #42") && strings.Contains(d, "task a1")
				})
			})
			r.quiet()
			if got := r.rt.sent(runs[1].Worker.Agent); len(got) != 0 {
				t.Errorf("a2 got %q while it waits, want no note", got)
			}
			if _, err := r.st.OpenTaskQuestion(t.Context(), "a2"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("open question of a2 = %v, want none", err)
			}
			if slices.Contains(r.log.all(), merged43) {
				t.Errorf("merge log = %v, want no merge of #43", r.log.all())
			}
			fc.addBase(migEarly)
			r.mergedWhileDown()
			got := r.handedOver()
			if !strings.Contains(got, "merge main and renumber to 0069") {
				t.Errorf("next run prompt = %q, want the note to renumber to 0069", got)
			}
		})
}

func TestClashWaitEnds(t *testing.T) {
	parallel(t)
	park := func(t *testing.T, fc *fakeClashes) (*mergeRig, []model.Run) {
		t.Helper()
		r, runs := clashRig(t, fc)
		fc.set(prNumber, migEarly)
		fc.set(prSecond, migLater)
		r.goMerge("a2")
		r.until(func() bool { return len(r.events("a2", model.EventMergeHeld)) > 0 })
		return r, runs
	}
	t.Run("CH-57_a_partner_that_merged_sends_the_worker_a_renumber_round_never_a_free_number", func(t *testing.T) {
		fc := newFakeClashes(migBase)
		r, _ := park(t, fc)
		fc.addBase(migEarly)
		r.mergedWhileDown()
		got := r.handedOver()
		if !strings.Contains(got, "merge main and renumber to 0069") {
			t.Errorf("next run prompt = %q, want the renumber note", got)
		}
		for _, d := range r.events("a2", model.EventClashDetected) {
			if strings.Contains(d, "its number is free") {
				t.Errorf("clash event %q, want no free number: the partner owns it", d)
			}
		}
	})
	t.Run("CH-57_a_partner_that_closed_unmerged_frees_the_number_and_the_PR_proceeds", func(t *testing.T) {
		fc := newFakeClashes(migBase)
		r, runs := park(t, fc)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "closed")
		})
		r.onLoop(func(ctx context.Context) { r.s.clashResumeScan(ctx, r.alpha()) })
		r.until(func() bool {
			return slices.ContainsFunc(r.events("a2", model.EventClashDetected), func(d string) bool {
				return d == ClashResumedDetail+"its number is free"
			})
		})
		if got := r.rt.sent(runs[1].Worker.Agent); len(got) != 0 {
			t.Errorf("a2 got %q, want no note: its number is free", got)
		}
	})
}

func TestClashResumeOf(t *testing.T) {
	series, err := clashSeries(config.Project{})
	if err != nil {
		t.Fatal(err)
	}
	w := model.OpenPR{Task: "a2", PR: 43}
	mine := clash.Entry{Task: "a2", PR: 43, Added: []string{migLater}}
	t.Run("CH-45_an_earlier_open_PR_keeps_the_task_waiting", func(t *testing.T) {
		early := clash.Entry{Task: "a1", PR: 42, Added: []string{migEarly}}
		if _, ok := clashResumeOf(series, w, []clash.Entry{early, mine}, []string{migBase}); ok {
			t.Error("resume = true, want the task to wait")
		}
	})
	t.Run("CH-45_a_taken_number_gets_main's_next_one", func(t *testing.T) {
		r, ok := clashResumeOf(series, w, []clash.Entry{mine}, []string{migBase, migEarly})
		if !ok || r.note != "merge main and renumber to 0069" {
			t.Errorf("resume = %+v %v, want the note for 0069", r, ok)
		}
	})
	t.Run("CH-45_a_free_number_needs_no_note", func(t *testing.T) {
		r, ok := clashResumeOf(series, w, []clash.Entry{mine}, []string{migBase, "store/migrations/0067_x.sql"})
		if !ok || r.note != "" {
			t.Errorf("resume = %+v %v, want none note", r, ok)
		}
	})
	t.Run("CH-45_a_PR_without_a_gapless_file_resumes_silently", func(t *testing.T) {
		r, ok := clashResumeOf(series, w, []clash.Entry{{Task: "a2", PR: 43, Added: []string{sharedGo}}}, nil)
		if !ok || r.note != "" {
			t.Errorf("resume = %+v %v, want none note", r, ok)
		}
	})
	t.Run("CH-45_clashWaiting_ends_at_the_resume_event", func(t *testing.T) {
		park := model.Event{Type: model.EventMergeHeld, Detail: fmt.Sprintf(ClashWaitDetail, "x") + "PR #1"}
		done := model.Event{Type: model.EventClashDetected, Detail: ClashResumedDetail + "x"}
		if !clashWaiting([]model.Event{park}) || clashWaiting([]model.Event{park, done}) || clashWaiting(nil) {
			t.Error("clashWaiting does not follow the park and resume events")
		}
	})
}

func TestClashScanUnreadable(t *testing.T) {
	parallel(t)
	t.Run("CH-31_an_unreadable_listing_is_logged_and_tells_nobody", func(t *testing.T) {
		fc := newFakeClashes()
		r, runs := clashRig(t, fc)
		fc.mu.Lock()
		fc.fail = errors.New("forge down")
		fc.mu.Unlock()
		r.onLoop(func(ctx context.Context) { r.s.clashScan(ctx, r.alpha(), runs[0], prNumber, true) })
		r.until(r.logged("clash check failed"))
		if got := r.rt.sent(runs[1].Worker.Agent); len(got) != 0 {
			t.Errorf("notes = %q, want none", got)
		}
	})
}

func TestClashResumeUnreadable(t *testing.T) {
	parallel(t)
	t.Run("CH-45_an_unreadable_listing_is_logged_and_resumes_nothing", func(t *testing.T) {
		fc := newFakeClashes(migBase)
		r, runs := clashRig(t, fc)
		fc.mu.Lock()
		fc.fail = errors.New("forge down")
		fc.mu.Unlock()
		r.onLoop(func(ctx context.Context) { r.s.clashResumeScan(ctx, r.alpha()) })
		r.until(r.logged("clash wait check failed"))
		if got := r.rt.sent(runs[1].Worker.Agent); len(got) != 0 {
			t.Errorf("notes = %q, want none", got)
		}
	})
}

func TestClashResumeTell(t *testing.T) {
	parallel(t)
	t.Run("CH-45_a_task_that_does_not_wait_gets_no_resume_event", func(t *testing.T) {
		r, _ := clashRig(t, newFakeClashes())
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.clashResumeTell(ctx, r.alpha(), clashResume{task: "a2"}) })
		r.quiet()
		if err != nil || len(r.events("a2", model.EventClashDetected)) != 0 {
			t.Errorf("err = %v, clash events = %q, want none", err, r.events("a2", model.EventClashDetected))
		}
	})
	t.Run("CH-45_a_free_number_ends_the_wait_without_a_note", func(t *testing.T) {
		r, runs := clashRig(t, newFakeClashes())
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMergeHeld, Project: projAlpha, TaskID: "a2",
				Detail: fmt.Sprintf(ClashWaitDetail, "x") + "PR #42"})
			return err
		})
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.clashResumeTell(ctx, r.alpha(), clashResume{task: "a2"}) })
		r.quiet()
		if got := r.events("a2", model.EventClashDetected); err != nil || len(got) != 1 ||
			!strings.HasPrefix(got[0], ClashResumedDetail) {
			t.Errorf("err = %v, clash events = %q, want one resume event", err, got)
		}
		if got := r.rt.sent(runs[1].Worker.Agent); len(got) != 0 {
			t.Errorf("notes = %q, want none", got)
		}
	})
}

func TestClashResumeOrder(t *testing.T) {
	parallel(t)
	t.Run("CH-45_waiting_tasks_resume_in_PR_open_order", func(t *testing.T) {
		fc := newFakeClashes(migBase)
		r, _ := clashRig(t, fc)
		fc.set(prNumber, migEarly)
		fc.set(prSecond, migLater)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			for _, id := range []model.TaskID{"a1", "a2"} {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMergeHeld, Project: projAlpha, TaskID: id,
					Detail: fmt.Sprintf(ClashWaitDetail, "x") + "PR #41"}); err != nil {
					return err
				}
			}
			return nil
		})
		var got []clashResume
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			got, err = r.s.clashResumeRead(t.Context(), r.alpha())
		}()
		<-done
		if err != nil || len(got) != 1 || got[0].task != "a1" || got[0].note != "merge main and renumber to 0069" {
			t.Errorf("resumes = %+v, err = %v, want only a1 with the note for 0069", got, err)
		}
	})
	t.Run("CH-45_a_scan_without_clash_checks_does_nothing", func(t *testing.T) {
		r, _ := clashRig(t, newFakeClashes())
		r.onLoop(func(ctx context.Context) {
			saved := r.s.d.Clashes
			r.s.d.Clashes = nil
			r.s.clashResumeScan(ctx, r.alpha())
			r.s.d.Clashes = saved
		})
		r.quiet()
	})
}

func TestClashResumeBaseUnreadable(t *testing.T) {
	parallel(t)
	t.Run("CH-45_an_unreadable_base_listing_keeps_the_task_parked", func(t *testing.T) {
		fc := newFakeClashes(migBase)
		r, runs := clashRig(t, fc)
		fc.set(prNumber, migEarly)
		fc.set(prSecond, migLater)
		r.goMerge("a2")
		r.until(func() bool { return len(r.events("a2", model.EventMergeHeld)) > 0 })
		fc.mu.Lock()
		fc.baseFail = errors.New("forge down")
		fc.mu.Unlock()
		r.onLoop(func(ctx context.Context) { r.s.clashResumeScan(ctx, r.alpha()) })
		r.until(r.logged("clash wait check failed"))
		if got := r.rt.sent(runs[1].Worker.Agent); len(got) != 0 {
			t.Errorf("notes = %q, want none", got)
		}
	})
}

func TestClashWaitWriteFails(t *testing.T) {
	parallel(t)
	t.Run("CH-45_a_failed_write_of_the_end_of_the_wait_is_an_error", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.clashes = newFakeClashes()
		r.storeOpts = []store.Option{store.WithWriteHook(failWrites("("+string(model.EventClashDetected), 1))}
		r.reopen()
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.quiet()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMergeHeld, Project: projAlpha, TaskID: "a2",
				Detail: fmt.Sprintf(ClashWaitDetail, "x") + "PR #42"})
			return err
		})
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.clashResumeTell(ctx, r.alpha(), clashResume{task: "a2"}) })
		r.quiet()
		if !errors.Is(err, errStoreDown) {
			t.Errorf("err = %v, want the store fault", err)
		}
	})
}

func TestClashParkWriteFails(t *testing.T) {
	parallel(t)
	t.Run("CH-45_a_failed_write_of_the_park_event_is_an_error", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.clashes = newFakeClashes()
		r.storeOpts = []store.Option{store.WithWriteHook(failWrites("("+string(model.EventMergeHeld), 1))}
		r.reopen()
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.quiet()
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.clashPark(ctx, r.alpha(), "a2", clashNote{}, nil) })
		r.quiet()
		if !errors.Is(err, errStoreDown) {
			t.Errorf("err = %v, want the store fault", err)
		}
		if got := r.events("a2", model.EventMergeHeld); len(got) != 0 {
			t.Errorf("merge_held events = %q, want none", got)
		}
	})
}

// seedPR stores task id in state with priority and one ended run that reported PR pr.
func (h *harness) seedPR(id model.TaskID, state model.TaskState, prio model.Priority, pr int) {
	h.t.Helper()
	task := ownerTask(id)
	task.Priority = prio
	h.addTask(task)
	run := RunID(id, 1)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Slot: 0, Branch: heldBranch, Token: "t",
			Worker: model.Worker{Agent: AgentName(id, 1)}}); err != nil {
			return err
		}
		return tx.SetRunResult(ctx, run, model.Result{Kind: model.ResultDonePR, PR: pr, Branch: heldBranch})
	})
	h.sql(fmt.Sprintf(`UPDATE tasks SET state = '%s' WHERE id = '%s'`, state, id))
	if state == model.TaskGating {
		h.sql(fmt.Sprintf(`UPDATE tasks SET pr = %d WHERE id = '%s'`, pr, id))
	}
	h.sql(fmt.Sprintf(`UPDATE runs SET state = 'succeeded' WHERE task_id = '%s'`, id))
}

func TestClashKeeperRanking(t *testing.T) {
	parallel(t)
	type seed struct {
		state model.TaskState
		prio  model.Priority
	}
	tests := []struct {
		name         string
		older, newer seed
		keep         model.TaskID
	}{
		{"CH-32_a_newer_ready_PR_keeps_the_number_over_an_older_running_one",
			seed{model.TaskRunning, model.PriorityHigh}, seed{model.TaskGating, model.PriorityNormal}, "c2"},
		{"CH-32_priority_decides_between_two_ready_PRs",
			seed{model.TaskGating, model.PriorityNormal}, seed{model.TaskGating, model.PriorityHigh}, "c2"},
		{"CH-32_the_older_PR_keeps_it_on_equal_rank",
			seed{model.TaskGating, model.PriorityNormal}, seed{model.TaskGating, model.PriorityNormal}, "c1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := newFakeClashes()
			fc.set(10, adrEarly)
			fc.set(20, adrLater)
			h := newHarness(t, mergeConfig())
			h.clashes = fc
			h.seedPR("c1", tt.older.state, tt.older.prio, 10)
			h.seedPR("c2", tt.newer.state, tt.newer.prio, 20)
			h.start()
			notes, err := h.s.clashRead(t.Context(), h.alpha(), 10)
			if err != nil {
				t.Fatalf("clashRead = %v", err)
			}
			if len(notes) != 1 || notes[0].c.Keep.Task != tt.keep {
				t.Errorf("clash notes = %+v, want one kept by %s", notes, tt.keep)
			}
		})
	}
}

func TestClashParkTwice(t *testing.T) {
	parallel(t)
	t.Run("CH-45_a_task_already_parked_appends_no_second_park_event", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.clashes = newFakeClashes()
		r.start()
		r.quiet()
		park := model.Event{Type: model.EventMergeHeld, Detail: fmt.Sprintf(ClashWaitDetail, "x") + "PR #42"}
		var err error
		before := r.marker()
		r.onLoop(func(ctx context.Context) {
			err = r.s.clashPark(ctx, r.alpha(), "a2", clashNote{}, []model.Event{park})
		})
		r.quiet()
		if err != nil {
			t.Errorf("clashPark of a parked task = %v, want nil", err)
		}
		if got := r.marker(); got != before+2 {
			t.Errorf("event seq after the parked call = %d, want %d: only the two markers, no park event", got, before+2)
		}
	})
}

func TestReportedPRReady(t *testing.T) {
	done := &model.Result{Kind: model.ResultDonePR, PR: 5}
	tests := []struct {
		name  string
		state model.TaskState
		runs  []model.Run
		want  bool
	}{
		{"CH-32_a_running_task_whose_run_reported_a_PR_is_ready", model.TaskRunning,
			[]model.Run{{State: model.RunReported, Result: done}}, true},
		{"CH-32_a_run_with_a_recorded_done_pr_is_ready_before_the_loop_moves_it_to_reported", model.TaskRunning,
			[]model.Run{{State: model.RunWorking, Result: done}}, true},
		{"CH-32_a_running_task_without_a_result_is_not_ready", model.TaskRunning,
			[]model.Run{{State: model.RunWorking}}, false},
		{"CH-32_a_reported_run_without_a_PR_is_not_ready", model.TaskRunning,
			[]model.Run{{State: model.RunReported, Result: &model.Result{Kind: model.ResultNothing}}}, false},
		{"CH-32_a_task_without_runs_is_not_ready", model.TaskRunning, nil, false},
		{"CH-32_a_paused_task_is_not_ready", model.TaskPaused,
			[]model.Run{{State: model.RunReported, Result: done}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reportedPR(model.Task{State: tt.state}, tt.runs); got != tt.want {
				t.Errorf("reportedPR = %v, want %v", got, tt.want)
			}
		})
	}
}
