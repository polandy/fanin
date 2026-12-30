package sched

import (
	"context"
	"encoding/json"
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
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/headless"
)

const (
	headFirst  = "abc123"
	headPushed = "def456"
)

var errReview = errors.New("review comment unreadable")

// fakeReviewer records the head of each review and the head it was asked for, and answers from errs in turn; a review that succeeds makes the
// forge answer its entry of posts, as the posted status would. With hold set, the first review signals held and
// waits for hold to close.
type fakeReviewer struct {
	mu    sync.Mutex
	f     *fakeForge
	heads []string
	asked []string
	since []string
	errs  []error
	posts []forge.PR
	// failPosts answers the forge with the PR at index i when review i fails, before the failure is reported.
	failPosts map[int]forge.PR
	// findings are what every review returns.
	findings []model.Finding
	// verdict is what every review that posts returns; empty is ready.
	verdict model.ReviewVerdict
	// readyFrom is the 1-based review count from which every review is ready; zero keeps verdict.
	readyFrom int
	// blockers are the blockers the i-th review returns; a review past the list returns none.
	blockers [][]model.Blocker
	// desc is the description fingerprint every review returns.
	desc string
	// reading is what every review that posts says it read.
	reading ReviewReading
	hold    chan struct{}
	held    chan struct{}
	// late makes the held review wait for its cancel, signal cancelled, and return its outcome after hold anyway.
	late      bool
	cancelled chan struct{}
	// cleared holds, per Clear call, the number of reviews run before it.
	cleared []int
	// accepts are the heads whose review an owner acceptance passed; acceptErr fails every Accept.
	accepts   []string
	acceptErr error
	// facts are the facts every review saw; factsNow, nowHead and factsErr answer Facts, factCalls counts its calls.
	facts     []model.Fact
	factsNow  []model.Fact
	nowHead   string
	factsErr  error
	factCalls int
}

func (r *fakeReviewer) Review(ctx context.Context, _ config.Project, _ model.Run, pr int,
	gated, since string) (ReviewOutcome, error) {
	head, err := r.f.PR(ctx, repoAlpha, pr)
	if err != nil {
		return ReviewOutcome{}, err
	}
	r.mu.Lock()
	i := len(r.heads)
	r.heads = append(r.heads, head.HeadSHA)
	r.asked = append(r.asked, gated)
	r.since = append(r.since, since)
	verdict, readyFrom, facts := r.verdict, r.readyFrom, slices.Clone(r.facts)
	var post forge.PR
	if i < len(r.posts) {
		post = r.posts[i]
	}
	r.mu.Unlock()
	if r.hold != nil && i == 0 {
		r.held <- struct{}{}
		if r.late {
			<-ctx.Done()
			r.cancelled <- struct{}{}
			<-r.hold
		} else {
			select {
			case <-r.hold:
			case <-ctx.Done():
				return ReviewOutcome{}, ctx.Err()
			}
		}
	}
	if i < len(r.errs) && r.errs[i] != nil {
		if pr, ok := r.failPosts[i]; ok {
			r.f.answer(pr)
		}
		return ReviewOutcome{}, r.errs[i]
	}
	if post.HeadSHA != "" {
		r.f.answer(post)
	}
	if verdict == "" || (readyFrom > 0 && i+1 >= readyFrom) {
		verdict = model.ReviewReady
	}
	var blockers []model.Blocker
	if i < len(r.blockers) {
		blockers = r.blockers[i]
	}
	return ReviewOutcome{Head: head.HeadSHA, Verdict: verdict, Findings: r.findings, Blockers: blockers, Description: r.desc,
		Facts: facts, Reading: r.reading}, nil
}

func (r *fakeReviewer) Clear(_ context.Context, _ config.Project, pr int) error {
	if pr != prNumber {
		return fmt.Errorf("clear the review worktree of #%d, want #%d", pr, prNumber)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleared = append(r.cleared, len(r.heads))
	return nil
}

func (r *fakeReviewer) clearedAt() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.cleared)
}

func (r *fakeReviewer) askedFor() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

func (r *fakeReviewer) sinces() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.since)
}

func (r *fakeReviewer) reviewed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.heads)
}

// noReviewPR has green CI at head and no fanin/review status.
func noReviewPR(head string) forge.PR {
	pr := greenPR()
	pr.HeadSHA, pr.Checks = head, pr.Checks[:1]
	return pr
}

func greenAt(head string) forge.PR {
	pr := greenPR()
	pr.HeadSHA = head
	return pr
}

// reviewRig is a merge rig whose forge answers first and whose reviewer posts posts in turn.
func reviewRig(t *testing.T, cfg config.Config, first forge.PR, posts ...forge.PR) (*mergeRig, *fakeReviewer) {
	t.Helper()
	r := prRig(t, cfg, first)
	rv := &fakeReviewer{f: r.f, posts: posts}
	r.reviewer = rv
	return r, rv
}

// see SCENARIOS QL-14
func TestReviewFindingEvents(t *testing.T) {
	parallel(t)
	t.Run("QL-14_each_finding_is_a_review_finding_event_beside_review_posted", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		rv.findings = []model.Finding{
			{Rule: "wrap-errors", Layer: model.LayerCheck, Path: "a.go", Severity: model.SeverityMajor},
			{Rule: "new-key", Layer: model.LayerHuman, Path: "b.go", Severity: model.SeverityMinor}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		var got []model.Finding
		for _, d := range r.events("a1", model.EventReviewFinding) {
			var f model.Finding
			if err := json.Unmarshal([]byte(d), &f); err != nil {
				t.Fatalf("event detail %q: %v", d, err)
			}
			got = append(got, f)
		}
		if diff := cmp.Diff(rv.findings, got); diff != "" {
			t.Errorf("review_finding events (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventReviewPosted); len(n) != 1 {
			t.Errorf("review_posted events = %q, want one", n)
		}
	})

	t.Run("QL-14_a_review_without_findings_records_no_finding_event", func(t *testing.T) {
		r, _ := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if n := r.events("a1", model.EventReviewFinding); len(n) != 0 {
			t.Errorf("review_finding events = %q, want none", n)
		}
		if n := r.events("a1", model.EventReviewPosted); len(n) != 1 {
			t.Errorf("review_posted events = %q, want one", n)
		}
	})
}

// see SCENARIOS OC-3, concept D5
func TestFaninReview(t *testing.T) {
	parallel(t)
	t.Run("OC-3_green_CI_without_a_review_runs_one_review_and_its_status_merges", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-3_a_new_head_gets_a_new_review", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), noReviewPR(headPushed), greenAt(headPushed))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst, headPushed}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-3_red_CI_runs_no_review_and_the_fixed_head_is_reviewed", func(t *testing.T) {
		red := noReviewPR(headFirst)
		red.Checks[0].State = forge.CheckFailure
		r, rv := reviewRig(t, mergeConfig(), red, greenAt(headPushed))
		r.start()
		run := r.startPR("a1", "")
		if text := r.redRound(run, 1); !strings.Contains(text, "failed: ci") {
			t.Errorf("nudge = %q, want the failed CI", text)
		}
		if got := rv.reviewed(); len(got) != 0 {
			t.Errorf("reviewed heads = %v, want none on red CI", got)
		}
		r.f.answer(noReviewPR(headPushed))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headPushed}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-3_a_failed_review_posts_nothing_is_logged_and_runs_again_on_the_next_tick", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, greenAt(headFirst))
		rv.errs = []error{errReview}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		failures := r.failures()
		r.until(func() bool { return failures() == 1 })
		if _, ok := r.timers("a1")[gate.TimerRetry]; !ok {
			t.Errorf("timers = %v, want a %s", r.timers("a1"), gate.TimerRetry)
		}
		if got := rv.reviewed(); len(got) != 1 {
			t.Errorf("reviewed heads = %v, want one before the tick", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
		if logs := r.logs.String(); !strings.Contains(logs, ReviewFailed) || !strings.Contains(logs, errReview.Error()) {
			t.Errorf("log lacks %q with %q:\n%s", ReviewFailed, errReview, logs)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst, headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-3_a_review_run_takes_no_worker_slot", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 2, 2
		r, rv := reviewRig(t, cfg, noReviewPR(headFirst), greenAt(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		r.addTask(ownerTask("a0"))
		r.sql(`UPDATE tasks SET state = 'done' WHERE id = 'a0'`)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		stacked := ownerTask("a2")
		stacked.After = []model.TaskID{"a0"}
		r.addTask(stacked)
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		second := r.run(RunID("a2", 1))
		if second.Slot != 2 {
			t.Errorf("slot of a2 = %d, want 2 while a1 is reviewed", second.Slot)
		}
		close(rv.hold)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("OC-3_a_review_cut_short_by_a_restart_runs_again_after_the_tick", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, greenAt(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		defer close(rv.hold)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		r.restart()
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst, headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})
}

// failures counts the failed review runs of a1 whose end is committed, retry timer included.
func (r *mergeRig) failures() func() int {
	return func() int {
		n := 0
		for _, a := range r.attrs("a1", model.EventReviewResult) {
			if a[model.AttrVerdict] == string(model.ReviewFailed) {
				n++
			}
		}
		return n
	}
}

// see SCENARIOS OC-13
func TestFaninReviewNotSettled(t *testing.T) {
	parallel(t)
	t.Run("OC-13_a_review_on_pending_checks_counts_no_attempt_and_runs_again_after_the_watch", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, greenAt(headFirst))
		rv.errs = []error{fmt.Errorf("check render is pending: %w", review.ErrNotSettled)}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.events("a1", model.EventReviewFailed)) == 1 }) // stored with the watch deadline
		if !strings.Contains(r.logs.String(), ReviewWaits) {
			t.Errorf("log lacks %q:\n%s", ReviewWaits, r.logs.String())
		}
		if n := r.failures()(); n != 0 {
			t.Errorf("failed reviews = %d, want none counted", n)
		}
		r.advance(gate.WatchInterval) // the gate reads again after the watch interval, before gate.RetryInterval
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst, headFirst}, rv.askedFor()); diff != "" {
			t.Errorf("heads asked for (-want +got):\n%s", diff)
		}
		want := []string{"#42 head " + headFirst + ": check render is pending: " + review.ErrNotSettled.Error(),
			"#42 head " + headFirst}
		got := append(r.events("a1", model.EventReviewFailed), r.events("a1", model.EventReviewPosted)...)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("review events (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS OC-14
func TestFaninReviewEnds(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name  string
		err   error
		event model.EventType
		log   string
	}{
		{"with_a_post", nil, model.EventReviewPosted, ReviewPosted},
		{"with_an_error", errReview, model.EventReviewFailed, ReviewFailed},
		{"on_a_timeout", headless.ErrTimeout, model.EventReviewTimedOut, ReviewTimedOut},
	} {
		t.Run("OC-14_a_review_run_ending_"+tc.name+"_logs_and_records_the_pr_and_head", func(t *testing.T) {
			r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst))
			rv.errs = []error{tc.err}
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			r.until(func() bool { return len(r.events("a1", tc.event)) == 1 })
			want := "#42 head " + headFirst
			if tc.err != nil {
				want += ": " + tc.err.Error()
			}
			if got := r.events("a1", tc.event)[0]; got != want {
				t.Errorf("%s detail = %q, want %q", tc.event, got, want)
			}
			if logs := r.logs.String(); strings.Count(logs, tc.log) != 1 || !strings.Contains(logs, "head="+headFirst) {
				t.Errorf("log lacks one %q with head=%s:\n%s", tc.log, headFirst, logs)
			}
			ends := 0
			for _, e := range []model.EventType{model.EventReviewPosted, model.EventReviewFailed,
				model.EventReviewTimedOut} {
				ends += len(r.events("a1", e))
			}
			if ends != 1 {
				t.Errorf("review end events = %d, want 1", ends)
			}
		})
	}
}

// see SCENARIOS OC-3
func TestFaninReviewCap(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"no_comment", review.ErrNoComment},
		{"unreadable_verdict", review.ErrUnreadable},
		{"timeout", headless.ErrTimeout},
	} {
		t.Run("OC-3_a_review_that_fails_on_one_head_goes_to_the_owner_after_the_cap_"+tc.name, func(t *testing.T) {
			r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst))
			for range ReviewAttempts {
				rv.errs = append(rv.errs, tc.err)
			}
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			failures := r.failures()
			for i := 1; i < ReviewAttempts; i++ {
				r.until(func() bool { return failures() == i })
				if got := r.task("a1").State; got != model.TaskGating {
					t.Fatalf("task state after %d failures = %s, want %s", i, got, model.TaskGating)
				}
				r.advance(gate.RetryInterval)
			}
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			detail := r.lastDetail("a1")
			want := fmt.Sprintf("head %s failed %d of %d times", headFirst, ReviewAttempts, ReviewAttempts)
			if !strings.Contains(detail, want) || !strings.Contains(detail, tc.err.Error()) {
				t.Errorf("task detail = %q, want %q and %q", detail, want, tc.err)
			}
			if logs := r.logs.String(); !strings.Contains(logs, ReviewCapped) {
				t.Errorf("log lacks %q:\n%s", ReviewCapped, logs)
			}
			r.until(func() bool {
				return slices.ContainsFunc(r.nt.sent(), func(n notify.Note) bool {
					return n.Text == detail
				})
			})
			r.advance(gate.RetryInterval)
			if got := len(rv.reviewed()); got != ReviewAttempts {
				t.Errorf("review runs = %d, want %d and none after the hand-over", got, ReviewAttempts)
			}
			if got := r.task("a1").State; got != model.TaskNeedsOwner {
				t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
			}
		})
	}

	t.Run("OC-3_a_new_head_starts_the_count_again", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, forge.PR{}, forge.PR{}, forge.PR{},
			greenAt(headPushed))
		rv.errs = []error{errReview, errReview, errReview, errReview}
		rv.failPosts = map[int]forge.PR{ReviewAttempts - 2: noReviewPR(headPushed)}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		failures := r.failures()
		for i := 1; i <= 4; i++ {
			r.until(func() bool { return failures() >= i })
			r.advance(gate.RetryInterval)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		want := []string{headFirst, headFirst, headPushed, headPushed, headPushed}
		if diff := cmp.Diff(want, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS OC-15, OC-16
func TestFaninReviewOncePerHead(t *testing.T) {
	parallel(t)
	t.Run("OC-15_a_pending_head_starts_no_review_until_its_checks_are_green", func(t *testing.T) {
		pending := noReviewPR(headFirst)
		pending.Checks[0].State = forge.CheckPending
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r, rv := reviewRig(t, cfg, pending, greenAt(headFirst))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		if got := rv.reviewed(); len(got) != 0 {
			t.Errorf("reviewed heads = %v, want none while a check is pending", got)
		}
		r.f.answer(noReviewPR(headFirst))
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-15_an_unchanged_head_is_never_reviewed_twice", func(t *testing.T) {
		// The posted status does not show yet: the head reads as unreviewed again.
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), noReviewPR(headFirst))
		r.start()
		run := r.startPR("a1", "")
		if text := r.redRound(run, 1); !strings.Contains(text, "no review for head "+headFirst) {
			t.Errorf("nudge = %q, want the missing review", text)
		}
		r.f.answer(greenAt(headFirst))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-15_a_gate_read_from_before_the_review_ended_is_read_again_and_nudges_nobody", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		read, release := r.f.holdRead(func(pr forge.PR) bool { return !hasReview(pr) })
		// Started on the loop: a clock step would also start the head poll, whose read could be the held one.
		r.onLoop(func(ctx context.Context) {
			if err := r.s.gateTurn(ctx, r.alpha(), run, prNumber); err != nil {
				t.Error(err)
			}
		})
		r.await(read)
		close(rv.hold)
		r.until(func() bool { return len(r.events("a1", model.EventReviewPosted)) == 1 })
		release()
		r.until(func() bool {
			return r.task("a1").State == model.TaskDone || len(r.events("a1", model.EventWorkerNudged)) > 0
		})
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none for a review posted while the gate was read", n)
		}
		if got := r.task("a1").State; got != model.TaskDone {
			t.Errorf("task state = %s, want %s", got, model.TaskDone)
		}
		if logs := r.logs.String(); !strings.Contains(logs, ReviewOutran) {
			t.Errorf("log lacks %q:\n%s", ReviewOutran, logs)
		}
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-16_the_review_of_a_new_head_names_the_head_reviewed_last", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), noReviewPR(headPushed), greenAt(headPushed))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{"", headFirst}, rv.sinces()); diff != "" {
			t.Errorf("reviewed since (-want +got):\n%s", diff)
		}
	})
}
