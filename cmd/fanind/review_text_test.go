package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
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

// lateCommentForge is hintForge whose PR gets an unmarked not ready comment of the review login once the reviewer ran.
type lateCommentForge struct {
	*hintForge
	runner *promptRunner
}

func (f lateCommentForge) Comments(context.Context, string, int) ([]forge.Comment, error) {
	if !strings.Contains(f.runner.text(), "fanin rules for this run") {
		return nil, nil
	}
	return []forge.Comment{{ID: 1, URL: "https://github.com/o/r/pull/7#issuecomment-1", Login: "octo",
		Body: "## PR quality review\n\n- fix Z\n\nMerge readiness: Not ready"}}, nil
}

// see SCENARIOS OC-83, OC-85
func TestDaemonReviewKeepsAHeldNotReadyOC85(t *testing.T) {
	s := newHintSeam(t)
	s.forges.texts = review.Texts(t.TempDir())
	var err error
	if s.forges.res, err = forge.NewResolver(map[string]forge.Named{"f": {Kind: forge.KindGitHub,
		Client: lateCommentForge{s.client, s.runner}}}, map[string]string{projectBeta: "f"}); err != nil {
		t.Fatal(err)
	}
	rv := newReviews(s.forges, s.runner, &endedClock{Clock: s.clk}, slog.New(slog.DiscardHandler), s.st, nil)
	out, err := rv.Review(t.Context(), s.p, reviewRun, ghPRNumber, hexHead, "")
	if err != nil || out.Verdict != model.ReviewNotReady || !out.Held {
		t.Fatalf("Review = %+v, %v; want a held not ready", out, err)
	}
	if got, err := s.forges.ReviewText(t.Context(), s.p, ghPRNumber); err != nil || !strings.Contains(got, "not ready") {
		t.Errorf("ReviewText = %q, %v; want the held review fanind kept", got, err)
	}
}
