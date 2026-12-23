package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// keyedReviewer is a reviewer over a store that holds one review_finding event of detail for project beta.
func keyedReviewer(t *testing.T, detail string) (*reviews, *bytes.Buffer, *testutil.RecordingRunner) {
	t.Helper()
	f, _, r, err := forgeSeam(t, faninConfig(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	err = st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewFinding, Project: projectBeta,
			TaskID: "t0", Detail: detail})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	return newReviews(f, r, clk, slog.New(slog.NewTextHandler(&logs, nil)), st, nil), &logs, r
}

// see SCENARIOS LR-22
func TestLRKnownKeysAbsent(t *testing.T) {
	const good = `{"rule":"test-names","layer":"review","path":"a.go","severity":"minor"}`
	t.Run("LR-21_the_request_carries_the_keys_of_the_project", func(t *testing.T) {
		rv, _, _ := keyedReviewer(t, good)
		req, err := rv.request(t.Context(), config.Project{Name: projectBeta}, reviewRun, ghPRNumber)
		if err != nil {
			t.Fatal(err)
		}
		want := []review.RuleKey{{Key: "test-names", Layer: model.Layer("review")}}
		if diff := cmp.Diff(want, req.KnownKeys); diff != "" {
			t.Errorf("keys (-want +got):\n%s", diff)
		}
	})
	t.Run("LR-22_an_unreadable_finding_warns_and_leaves_no_keys", func(t *testing.T) {
		rv, logs, _ := keyedReviewer(t, "no json")
		req, err := rv.request(t.Context(), config.Project{Name: projectBeta}, reviewRun, ghPRNumber)
		if err != nil {
			t.Fatal(err)
		}
		if req.KnownKeys != nil || req.TaskID != reviewRun.TaskID || req.Round != 1 {
			t.Errorf("request = %+v; want round 1 of %s without keys", req, reviewRun.TaskID)
		}
		if got := logs.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, "rule keys") {
			t.Errorf("log = %q, want a warning about the rule keys", got)
		}
	})
	t.Run("LR-22_the_review_runs_on_past_an_unreadable_finding", func(t *testing.T) {
		rv, _, r := keyedReviewer(t, "no json")
		_, cfg, _, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Expect(originArgv, origin)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		if _, err := rv.Review(t.Context(), betaOf(t, cfg), reviewRun, ghPRNumber, reviewHead, ""); err == nil {
			t.Error("Review = nil, want the unreadable PR")
		}
		r.Done()
	})
}
