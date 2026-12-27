package sched

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
)

const (
	heldHead  = "abc1234def5678"
	heldLogin = "review-account"
	heldSkill = "/held-review"
	heldOK    = `{"is_error":false,"result":"done","usage":{"input_tokens":1,"output_tokens":1}}`
	heldReady = "## PR quality review\n\n```fanin-findings\n[]\n```\n\nMerge readiness: Ready"
	heldNot   = "## PR quality review\n\n```fanin-findings\n[]\n```\n\n```fanin-blockers\n" +
		`[{"id":"B1","class":"must-fix","impact":"wrong-behaviour","summary":"s",` +
		`"evidence":"x.go:1","acceptance":"a","status":"open"}]` +
		"\n```\n\nMerge readiness: Not ready"
)

var heldMarker = regexp.MustCompile("<!-- fanin-review-run: [A-Z0-9]+ -->")

// heldTry is one claude run: it posts the comments unmarked, marked and then late, which has no marker either, and
// then fails with err when set.
type heldTry struct {
	unmarked, marked, late []string
	err                    error
}

// realReviewer is a PRReviewer that runs review.Reviewer over a PR thread and a scripted claude; past the script every
// run posts a marked Ready.
type realReviewer struct {
	*fakeReviewer
	rev *review.Reviewer
	st  *store.Store

	mu       sync.Mutex
	tries    []heldTry
	runs     int
	thread   []forge.Comment
	statuses []forge.StatusState
	// postFails is how many status posts fail first.
	postFails int
}

func newRealReviewer(t *testing.T, r *mergeRig, tries []heldTry, postFails int) *realReviewer {
	t.Helper()
	rr := &realReviewer{fakeReviewer: &fakeReviewer{f: r.f}, st: r.st, tries: tries, postFails: postFails}
	rr.rev = review.New(headless.New(rr), rr, rr, rr, review.Config{Skill: heldSkill, Model: "sonnet", Timeout: time.Hour},
		review.WithTexts(review.Texts(t.TempDir())))
	r.reviewer = rr
	return rr
}

func (r *realReviewer) Review(ctx context.Context, p config.Project, run model.Run, pr int,
	head, since string) (ReviewOutcome, error) {
	ledger, _, err := r.st.BlockerLedger(ctx, p.Name, pr)
	if err != nil {
		return ReviewOutcome{}, err
	}
	res, err := r.rev.Review(ctx, review.Request{Project: p.Name, TaskID: run.TaskID, RunID: run.ID, Repo: repoAlpha,
		Number: pr, Head: head, Since: since, Dir: p.Path, Ledger: ledger})
	if err != nil {
		return ReviewOutcome{}, err
	}
	verdict := model.ReviewNotReady
	if res.Verdict == review.Ready {
		verdict = model.ReviewReady
	}
	return ReviewOutcome{Head: res.HeadSHA, Verdict: verdict, Blockers: res.Blockers, Description: res.Description,
		Held: res.Held}, nil
}

// Run answers git, gh and claude.
func (r *realReviewer) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	argv := strings.Join(cmd.Argv, " ")
	switch {
	case cmd.Argv[0] == headless.Command:
		return r.claude(string(heldMarker.Find(cmd.Stdin)))
	case cmd.Argv[0] == "gh":
		return runtime.Result{Stdout: []byte(heldLogin)}, nil
	case strings.Contains(argv, "rev-list --parents"):
		return runtime.Result{Stdout: []byte(heldHead + " 0123456789abcdef\n")}, nil
	case strings.Contains(argv, "log --reverse"):
		return runtime.Result{Stdout: []byte("\x1e" + heldHead + "\n\nx.go\n")}, nil
	case strings.Contains(argv, "merge-base"):
		return runtime.Result{Stdout: []byte("0123456789abcdef\n")}, nil
	}
	return runtime.Result{}, nil
}

func (r *realReviewer) claude(mark string) (runtime.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	try := heldTry{marked: []string{heldReady}}
	if r.runs < len(r.tries) {
		try = r.tries[r.runs]
	}
	r.runs++
	post := func(body string) {
		id := len(r.thread) + 1
		r.thread = append(r.thread, forge.Comment{ID: int64(id), Body: body, URL: "https://example.test/c/" + strconv.Itoa(id),
			Login: heldLogin})
	}
	for _, b := range try.unmarked {
		post(b)
	}
	for _, b := range try.marked {
		post(strings.Replace(b, "\n", "\n"+mark+"\n", 1))
	}
	for _, b := range try.late {
		post(b)
	}
	return runtime.Result{Stdout: []byte(heldOK)}, try.err
}

func (r *realReviewer) PR(ctx context.Context, repo string, n int) (forge.PR, error) {
	return r.f.PR(ctx, repo, n)
}

func (r *realReviewer) Files(context.Context, string, int) ([]string, error) {
	return []string{"x.go"}, nil
}

func (r *realReviewer) Comments(context.Context, string, int) ([]forge.Comment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.thread), nil
}

func (r *realReviewer) CommitChecks(context.Context, string, string) ([]forge.Check, error) {
	return nil, nil
}

// PostStatus puts st on the PR head the gate reads.
func (r *realReviewer) PostStatus(_ context.Context, st forge.Status) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.postFails > 0 {
		r.postFails--
		return errReview
	}
	r.statuses = append(r.statuses, st.State)
	pr := noReviewPR(heldHead)
	state := forge.CheckFailure
	if st.State == forge.StatusSuccess {
		state = forge.CheckSuccess
	}
	pr.Checks = append(slices.Clone(pr.Checks), forge.Check{Name: st.Context, State: state, Description: st.Description,
		UpdatedAt: epoch.Add(time.Minute)})
	r.f.answer(pr)
	return nil
}

func (r *realReviewer) RecordUsage(context.Context, model.TokenUsage) error { return nil }

func (r *realReviewer) RegisterResource(context.Context, model.Resource) error { return nil }

func (r *realReviewer) RemoveResource(context.Context, string, string, model.ResourceKind, string) error {
	return nil
}

func (r *realReviewer) ReleaseResourceAt(context.Context, model.ResourceKind, string) error {
	return nil
}

func (r *realReviewer) posted() []forge.StatusState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.statuses)
}

// see SCENARIOS OC-85
func TestNotReadyOutlivesAFailedReviewOC85(t *testing.T) {
	parallel(t)
	not := []string{heldNot}
	for name, tc := range map[string]struct {
		tries     []heldTry
		postFails int
		// calls is how many failed review calls come before the not ready is on the head.
		calls int
	}{
		"OC-85_both_tries_not_ready_without_the_marker":     {tries: []heldTry{{unmarked: not}, {unmarked: not}}},
		"OC-85_not_ready_without_the_marker_then_nothing":   {tries: []heldTry{{unmarked: not}, {}}},
		"OC-85_not_ready_without_the_marker_then_a_timeout": {tries: []heldTry{{unmarked: not}, {err: runtime.ErrTimeout}}},
		"OC-85_not_ready_without_the_marker_then_a_marked_ready": {tries: []heldTry{{unmarked: not},
			{marked: []string{heldReady}}}},
		"OC-85_two_marked_not_ready_in_one_try_then_nothing": {tries: []heldTry{{marked: []string{heldNot, heldNot}}, {}}},
		"OC-85_a_marked_not_ready_only_in_the_last_try":      {tries: []heldTry{{}, {marked: []string{heldNot, heldNot}}}},
		"OC-85_a_not_ready_of_a_run_that_timed_out":          {tries: []heldTry{{marked: not, err: runtime.ErrTimeout}}, calls: 1},
		"OC-85_a_not_ready_whose_status_could_not_be_posted": {tries: []heldTry{{marked: not}}, postFails: 1, calls: 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := prRig(t, mergeConfig(), noReviewPR(heldHead))
			rv := newRealReviewer(t, r, tc.tries, tc.postFails)
			r.start()
			r.report(r.startPR("a1", ""), donePR)
			for call := 1; len(rv.posted()) == 0 && call < ReviewAttempts; call++ {
				r.until(func() bool { return len(rv.posted()) > 0 || r.failures()() == call })
				if len(rv.posted()) == 0 {
					r.advance(gate.RetryInterval)
				}
			}
			r.until(func() bool {
				return len(r.events("a1", model.EventWorkerNudged)) > 0 || r.taskIn("a1", model.TaskDone)()
			})
			if got := rv.posted(); len(got) != 1 || got[0] != forge.StatusFailure {
				t.Errorf("posted statuses = %v, want one failure", got)
			}
			if r.taskIn("a1", model.TaskDone)() {
				t.Error("the PR merged over the reviewer's not ready")
			}
			if n := r.failures()(); n != tc.calls {
				t.Errorf("failed review calls = %d, want %d", n, tc.calls)
			}
		})
	}
}

// heldBare is a not ready review that names no blocker.
const heldBare = "## PR quality review\n\n```fanin-findings\n[]\n```\n\nMerge readiness: Not ready"

// see SCENARIOS OC-85
func TestHeldNotReadyIsNoRoundOC85(t *testing.T) {
	parallel(t)
	for name, body := range map[string]string{"with_a_blocker": heldNot, "without_a_blocker": heldBare} {
		t.Run("OC-85_a_held_not_ready_"+name+"_is_no_round_and_no_acceptance_covers_it", func(t *testing.T) {
			r := prRig(t, mergeConfig(), noReviewPR(heldHead))
			rv := newRealReviewer(t, r, []heldTry{{unmarked: []string{body}}, {}}, 0)
			r.start()
			run, task := r.startPR("a1", ""), r.task("a1")
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				var l []model.Blocker
				for _, id := range []string{"B1", "fanind-not-ready"} {
					b := openBlocker(id, model.BlockerMustFix)
					b.Status = model.BlockerAccepted
					l = append(l, b)
				}
				_, err := tx.SaveBlockers(ctx, task, prNumber, l, nil, model.BlockerProgress{Rounds: 1})
				return err
			})
			r.report(run, donePR)
			r.until(func() bool {
				return len(r.events("a1", model.EventWorkerNudged)) > 0 || len(rv.accepted()) > 0 || r.taskIn("a1", model.TaskDone)()
			})
			if got := rv.accepted(); len(got) != 0 {
				t.Errorf("accepted heads = %v, want none: the acceptance is older than the not ready", got)
			}
			if got := rv.posted(); len(got) != 1 || got[0] != forge.StatusFailure {
				t.Errorf("posted statuses = %v, want one failure", got)
			}
			l, prog, err := r.st.BlockerLedger(t.Context(), projAlpha, prNumber)
			if err != nil || len(l) != 3 || !l[2].Open() || !l[2].InFixDiff {
				t.Errorf("ledger = %+v, %v; want one new open blocker", l, err)
			}
			if prog.Rounds != 1 {
				t.Errorf("rounds = %d, want the 1 of before: a held review is no round", prog.Rounds)
			}
			file := filepath.Join(r.files.RunDir(run.ID), "review-"+heldHead+".json")
			if out, err := readReviewResult(file, run, prNumber, heldHead); err != nil || !out.Held {
				t.Errorf("result file = %+v, %v; want it held, as a restart applies it", out, err)
			}
			evs, err := r.st.TaskEventsOfType(t.Context(), "a1", model.EventReviewResult)
			if err != nil || len(evs) != 1 || !strings.HasSuffix(evs[0].Detail, HeldDetail) {
				t.Errorf("review results = %+v, %v; want one marked as held", evs, err)
			}
		})
	}
}

// see SCENARIOS OC-85, OC-50
func TestHeldBlockerIsNoFollowUpOC85(t *testing.T) {
	parallel(t)
	t.Run("OC-85_a_held_must_fix_under_the_ID_of_an_open_follow_up_blocks_and_no_acceptance_covers_it", func(t *testing.T) {
		r := prRig(t, mergeConfig(), noReviewPR(heldHead))
		rv := newRealReviewer(t, r, []heldTry{{unmarked: []string{heldNot}}, {err: runtime.ErrTimeout}}, 0)
		r.start()
		run, task := r.startPR("a1", ""), r.task("a1")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			accepted, followUp := openBlocker("A1", model.BlockerMustFix), openBlocker("B1", model.BlockerFollowUp)
			accepted.Status = model.BlockerAccepted
			_, err := tx.SaveBlockers(ctx, task, prNumber, []model.Blocker{accepted, followUp}, nil,
				model.BlockerProgress{Rounds: 1})
			return err
		})
		r.report(run, donePR)
		r.until(func() bool {
			return len(r.events("a1", model.EventWorkerNudged)) > 0 || len(rv.accepted()) > 0 || r.taskIn("a1", model.TaskDone)()
		})
		if got := rv.accepted(); len(got) != 0 {
			t.Errorf("accepted heads = %v, want none: the owner accepted another blocker", got)
		}
		l, _, err := r.st.BlockerLedger(t.Context(), projAlpha, prNumber)
		if err != nil || len(l) != 3 || !l[2].Open() || l[2].Class != model.BlockerMustFix {
			t.Errorf("ledger = %+v, %v; want the held must-fix as a new open blocker", l, err)
		}
	})
}

// see SCENARIOS OC-85, OC-82, OC-50
func TestFinishedReviewKeepsAnUntrustedBlockerOC85(t *testing.T) {
	parallel(t)
	const (
		block    = "## PR quality review\n\n```fanin-findings\n[]\n```\n\n```fanin-blockers\n[%s]\n```\n\nMerge readiness: Not ready"
		followUp = `{"id":"B1","class":"follow-up","summary":"s","evidence":"x.go:1","acceptance":"a","status":"open"}`
	)
	noBlocker := []string{fmt.Sprintf(block, "")}
	accepted := func(id string) model.Blocker {
		b := openBlocker(id, model.BlockerMustFix)
		b.Status = model.BlockerAccepted
		return b
	}
	for name, tc := range map[string]struct {
		tries  []heldTry
		ledger []model.Blocker
	}{
		"an_unmarked_comment": {tries: []heldTry{{unmarked: []string{heldNot}, marked: noBlocker}},
			ledger: []model.Blocker{accepted("B1")}},
		"an_unmarked_comment_of_the_first_try": {tries: []heldTry{{unmarked: []string{heldNot}}, {marked: noBlocker}},
			ledger: []model.Blocker{accepted("B1")}},
		"a_remembered_comment": {tries: []heldTry{{unmarked: []string{heldNot}, err: runtime.ErrTimeout}, {marked: noBlocker}},
			ledger: []model.Blocker{accepted("B1")}},
		"one_of_two_marked_comments": {tries: []heldTry{{marked: []string{heldNot, noBlocker[0]}}, {marked: noBlocker}},
			ledger: []model.Blocker{accepted("B1")}},
		"an_unmarked_comment_with_the_ID_of_a_follow_up": {
			tries:  []heldTry{{unmarked: []string{heldNot}, marked: []string{fmt.Sprintf(block, followUp)}}},
			ledger: []model.Blocker{accepted("A1"), openBlocker("B1", model.BlockerFollowUp)}},
	} {
		t.Run("OC-85_no_acceptance_covers_the_blocker_of_"+name+"_in_a_finished_review", func(t *testing.T) {
			r := prRig(t, mergeConfig(), noReviewPR(heldHead))
			rv := newRealReviewer(t, r, tc.tries, 0)
			r.start()
			run, task := r.startPR("a1", ""), r.task("a1")
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SaveBlockers(ctx, task, prNumber, tc.ledger, nil, model.BlockerProgress{Rounds: 1})
				return err
			})
			r.report(run, donePR)
			if tc.tries[0].err != nil {
				r.until(func() bool { return r.failures()() == 1 })
				r.advance(gate.RetryInterval)
			}
			r.until(func() bool {
				return len(r.events("a1", model.EventWorkerNudged)) > 0 || len(rv.accepted()) > 0 || r.taskIn("a1", model.TaskDone)()
			})
			if got := rv.accepted(); len(got) != 0 {
				t.Errorf("accepted heads = %v, want none: the acceptance is older than the not ready", got)
			}
			if got := rv.posted(); len(got) != 1 || got[0] != forge.StatusFailure {
				t.Errorf("posted statuses = %v, want one failure", got)
			}
			evs, err := r.st.TaskEventsOfType(t.Context(), "a1", model.EventReviewResult)
			if err != nil || len(evs) == 0 || strings.HasSuffix(evs[len(evs)-1].Detail, HeldDetail) {
				t.Errorf("review results = %+v, %v; want the last of a finished review", evs, err)
			}
			l, _, err := r.st.BlockerLedger(t.Context(), projAlpha, prNumber)
			n := len(tc.ledger) // a comment without a blocker adds one more behind it
			if err != nil || len(l) <= n || !l[n].Open() || l[n].Class != model.BlockerMustFix {
				t.Errorf("ledger = %+v, %v; want the must-fix as a new open blocker", l, err)
			}
		})
	}
}

// see SCENARIOS OC-85, OC-82, OC-50
func TestFinishedReviewDropsNoUntrustedObjectionOC85(t *testing.T) {
	parallel(t)
	const (
		blockers = "## PR quality review\n\n```fanin-findings\n[]\n```\n\n```fanin-blockers\n[%s]\n```\n\nMerge readiness: Not ready"
		listed   = `{"id":"%s","class":"%s",%s"summary":"s","evidence":"x.go:1","acceptance":"a","status":"open"}`
		impact   = `"impact":"wrong-behaviour",`
	)
	bare := "## PR quality review\n\n- x.go:9 deletes user data.\n\nMerge readiness: Not ready"
	malformed := fmt.Sprintf(blockers, fmt.Sprintf(listed, "C9", "critical", impact)+",")
	followUp := fmt.Sprintf(blockers, fmt.Sprintf(listed, "B1", "follow-up", ""))
	newMustFix := fmt.Sprintf(blockers, fmt.Sprintf(listed, "B2", "must-fix", impact))
	with := func(id string, st model.BlockerStatus) model.Blocker {
		b := openBlocker(id, model.BlockerMustFix)
		b.Status = st
		return b
	}
	for name, tc := range map[string]struct {
		tries  []heldTry
		ledger []model.Blocker
		// stands starts the ID of the one blocker that keeps the head red.
		stands string
	}{
		"without_a_blocker_block": {tries: []heldTry{{marked: []string{heldNot}, late: []string{bare}}, {}, {}, {}},
			ledger: []model.Blocker{with("B1", model.BlockerAccepted)}, stands: review.HeldPrefix},
		"with_a_malformed_blocker_block": {tries: []heldTry{{marked: []string{heldNot}, late: []string{malformed}}, {}, {}, {}},
			ledger: []model.Blocker{with("B1", model.BlockerAccepted)}, stands: review.HeldPrefix},
		"with_a_done_blocker_open_as_a_follow_up": {tries: []heldTry{{unmarked: []string{followUp}}, {marked: []string{newMustFix}}},
			ledger: []model.Blocker{with("A1", model.BlockerAccepted), with("B1", model.BlockerDone)}, stands: "B1"},
	} {
		t.Run("OC-85_no_acceptance_covers_an_unmarked_not_ready_"+name+"_in_a_finished_review", func(t *testing.T) {
			r := prRig(t, mergeConfig(), noReviewPR(heldHead))
			rv := newRealReviewer(t, r, tc.tries, 0)
			r.start()
			run, task := r.startPR("a1", ""), r.task("a1")
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SaveBlockers(ctx, task, prNumber, tc.ledger, nil, model.BlockerProgress{Rounds: 1})
				return err
			})
			r.report(run, donePR)
			r.until(func() bool {
				return len(r.events("a1", model.EventWorkerNudged)) > 0 || len(rv.accepted()) > 0 || r.taskIn("a1", model.TaskDone)()
			})
			if got := rv.accepted(); len(got) != 0 {
				t.Errorf("accepted heads = %v, want none: the acceptance is older than the not ready", got)
			}
			if got := rv.posted(); len(got) != 1 || got[0] != forge.StatusFailure {
				t.Errorf("posted statuses = %v, want one failure", got)
			}
			l, _, err := r.st.BlockerLedger(t.Context(), projAlpha, prNumber)
			if err != nil {
				t.Fatal(err)
			}
			standing := slices.DeleteFunc(slices.Clone(l), func(b model.Blocker) bool {
				return !b.Open() || b.Class == model.BlockerFollowUp
			})
			if len(standing) != 1 || !strings.HasPrefix(standing[0].ID, tc.stands) || standing[0].Class != model.BlockerMustFix {
				t.Errorf("ledger = %+v; want one must-fix %s… to stand", l, tc.stands)
			}
		})
	}
}
