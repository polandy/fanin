package review_test

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// unnamedFix is a fix push after a not-ready review that also changes a file the review did not name (OC-16).
const unnamedFix = "internal/x.go\ninternal/y.go\n"

// openFollowUp is a ledger with one open blocker.
func openFollowUp() []model.Blocker {
	return []model.Blocker{{ID: "B2", Class: model.BlockerFollowUp, Summary: "rename", Evidence: "CLAUDE.md: names",
		Acceptance: "renamed", Status: model.BlockerOpen}}
}

// diffOnlyReview reviews the fix push of unnamedFix after the not-ready review of parentSHA, with the kept text texts
// and ledger, and returns the result, the prompt and the usage labels; finished is whether that text is a finished one.
func diffOnlyReview(t *testing.T, texts review.Texts, ledger []model.Blocker, finished bool) (review.Result, string,
	[]string) {
	t.Helper()
	captureLog(t)
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(fetchArgv, testutil.Reply{})
	rr.Expect(parentsArgv, ownCommit)
	if finished {
		rr.Expect(sinceAncestorArgv, testutil.Reply{})
		rr.Expect(sinceDiffArgv, testutil.Reply{Stdout: unnamedFix})
	}
	scriptRun(rr)
	f := notReadyParent(forge.StatusFailure)
	f.comments[1][1] = comment(10, withBlockers("["+followUpJSON+"]", kindReady))
	s := newSetup(rr, f)
	s.texts = texts
	req := sinceRequest()
	req.Ledger = ledger
	got, err := s.reviewer().Review(context.Background(), req)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	rr.Done()
	var labels []string
	for _, ev := range s.events.all() {
		labels = append(labels, ev.Label)
	}
	return got, claudePrompt(t, rr), labels
}

// see SCENARIOS OC-88: a run told to read only the diff since the last review is recorded as a fix diff of it, so it
// counts toward review.NewPartRun and sets no new-part baseline (OC-87).
func TestReviewDiffOnlyIsAFixDiffOC88(t *testing.T) {
	t.Run("OC-88_a_delta_review_of_the_diff_since_a_not_ready_review_is_recorded_as_a_fix_diff", func(t *testing.T) {
		got, p, labels := diffOnlyReview(t, keptTexts(t, parentSHA, notReadyBody), openFollowUp(), true)
		if got.Kind != model.ReviewFixDiff || got.Since != parentSHA || got.Fallback != "" {
			t.Errorf("Result kind %q since %q fallback %q, want %s since %s and no fallback", got.Kind, got.Since,
				got.Fallback, model.ReviewFixDiff, parentSHA)
		}
		if !strings.Contains(p, diffOnly) || strings.Contains(p, incrementalMark) {
			t.Errorf("prompt does not order the diff since the last review only, or carries the OC-16 note:\n%s", p)
		}
		if len(labels) != 1 || !strings.Contains(labels[0], string(model.ReviewFixDiff)) {
			t.Errorf("usage labels %v, want one labelled %s", labels, model.ReviewFixDiff)
		}
	})
	for _, tc := range []struct {
		name     string
		texts    func(t *testing.T) review.Texts
		ledger   []model.Blocker
		finished bool
		want     string
	}{
		{"OC-88_without_an_open_ledger_blocker_the_push_reads_the_whole_PR", func(t *testing.T) review.Texts {
			return keptTexts(t, parentSHA, notReadyBody)
		}, nil, true, ""},
		{"OC-88_after_a_held_kept_review_the_push_reads_the_whole_PR", func(t *testing.T) review.Texts {
			return rawTexts(t, []byte(`{"head":"`+parentSHA+`","body":"x","held":true}`))
		}, openFollowUp(), false, unfinishedNote},
		{"OC-88_after_an_unreadable_kept_review_the_push_reads_the_whole_PR", func(t *testing.T) review.Texts {
			return rawTexts(t, []byte(`{broken`))
		}, openFollowUp(), false, unfinishedNote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, p, _ := diffOnlyReview(t, tc.texts(t), tc.ledger, tc.finished)
			if got.Kind != model.ReviewWhole || got.Since != "" || got.Fallback != "" {
				t.Errorf("Result kind %q since %q fallback %q, want a whole review", got.Kind, got.Since, got.Fallback)
			}
			if strings.Contains(p, diffOnly) || !strings.Contains(p, tc.want) {
				t.Errorf("prompt orders the diff only or lacks %q:\n%s", tc.want, p)
			}
		})
	}
}
