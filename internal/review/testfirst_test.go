package review_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// TestTestFirstVF63 covers SCENARIOS VF-63: the review and the push check give the same fact for the same history.
func TestTestFirstVF63(t *testing.T) {
	const css, cssTest = "web/a.css", "web/a.test.css"
	for _, tt := range []struct {
		name string
		log  testutil.Reply
		pass bool
	}{
		{"source_and_test_together_is_broken", logOf([]string{css, cssTest}), false},
		{"test_before_source_is_ok", logOf([]string{cssTest}, []string{css}), true},
		{"docs_only_is_not_applicable", logOf([]string{specFile}), true},
		{"no_commit_is_not_applicable", testutil.Reply{}, true},
	} {
		t.Run("VF-63_"+tt.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(logArgv, tt.log)
			if !tt.pass {
				rr.Expect(trailerArgv, testutil.Reply{}) // a broken order reads its Test-First trailer (OC-74)
			}
			got, err := review.TestFirst(context.Background(), rr, repoDir, baseBranch, headSHA)
			if err != nil {
				t.Fatalf("TestFirst: %v", err)
			}
			rr.Done()
			if got.Name != model.FactTestFirst || got.Pass != tt.pass {
				t.Fatalf("fact = %+v, want %s with pass %t", got, model.FactTestFirst, tt.pass)
			}
			if tt.name == "no_commit_is_not_applicable" {
				return // the review refuses a head without a commit above the base
			}
			rr = testutil.NewRecordingRunner(t)
			rr.Expect(fetchArgv, testutil.Reply{})
			rr.Expect(logArgv, tt.log)
			if !tt.pass {
				rr.Expect(trailerArgv, testutil.Reply{}) // a broken order reads its Test-First trailer (OC-74)
			}
			_, facts, err := newSetup(rr, newForge(nil)).reviewer().Facts(context.Background(), request())
			if err != nil {
				t.Fatalf("Facts: %v", err)
			}
			rr.Done()
			if d := cmp.Diff([]model.Fact{got}, facts); d != "" {
				t.Errorf("review facts differ from TestFirst (-verify +review):\n%s", d)
			}
		})
	}
	t.Run("VF-63_an_unreadable_history_is_an_error", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(logArgv, gitFailure)
		if _, err := review.TestFirst(context.Background(), rr, repoDir, baseBranch, headSHA); err == nil {
			t.Fatal("TestFirst = nil error, want one")
		}
		rr.Done()
	})
}
