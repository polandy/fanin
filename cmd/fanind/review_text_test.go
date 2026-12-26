package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/sched"
)

// see SCENARIOS OC-83
func TestDaemonReviewTextOC83(t *testing.T) {
	t.Run("OC-83_the_nudge_reads_the_kept_text_and_no_PR_comment", func(t *testing.T) {
		f, cfg, r, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		f.texts = review.Texts(dir)
		p := betaOf(t, cfg)
		if _, err := f.ReviewText(t.Context(), p, ghPRNumber); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("ReviewText without a review = %v, want os.ErrNotExist", err)
		}
		if err := os.MkdirAll(filepath.Join(dir, p.Name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p.Name, "7.json"),
			[]byte(`{"head":"abc1234","body":"## PR quality review\n\n- fix X\n\nMerge readiness: Not ready"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := f.ReviewText(t.Context(), p, ghPRNumber)
		if err != nil || !strings.Contains(got, "fix X") {
			t.Errorf("ReviewText = %q, %v; want the kept review", got, err)
		}
		if n := len(r.Calls()); n != 0 {
			t.Errorf("%d forge calls, want none", n)
		}
	})
	t.Run("OC-83_an_opencode_review_leaves_the_text_the_nudge_reads", func(t *testing.T) {
		s := newHintSeam(t)
		s.p.ReviewModel, s.p.ScopeMode = ocModel, config.ScopeAdvise
		s.runner.review = `## PR quality review\n\n- fix Y\n\nMerge readiness: Not ready`
		s.forges.texts = review.Texts(t.TempDir())
		if err := (ocReviews{st: s.st, forges: s.forges, runner: s.runner}).Review(t.Context(), s.p,
			sched.OCPR{Repo: ghRepo, Number: ghPRNumber, TaskID: s.task.ID}); err != nil {
			t.Fatalf("Review: %v", err)
		}
		if got, err := s.forges.ReviewText(t.Context(), s.p, ghPRNumber); err != nil || !strings.Contains(got, "fix Y") {
			t.Errorf("ReviewText = %q, %v; want the opencode review", got, err)
		}
	})
}
