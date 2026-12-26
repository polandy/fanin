package review_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// TestReviewFactsOC63 covers SCENARIOS OC-63: a review returns the facts fanind computed for its prompt.
func TestReviewFactsOC63(t *testing.T) {
	for _, tc := range []struct {
		name string
		log  testutil.Reply
		pass bool
	}{
		{"test_first_passes", logOf([]string{testFile}, []string{srcFile}), true},
		{"source_first_fails", logOf([]string{srcFile}, []string{testFile}), false},
	} {
		t.Run("OC-63_"+tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(fetchArgv, testutil.Reply{})
			rr.Expect(parentsArgv, ownCommit)
			rr.Expect(addArgv, testutil.Reply{})
			rr.Expect(logArgv, tc.log)
			if !tc.pass {
				rr.Expect(packagesArgv(strings.Repeat("1", 16), "internal/x/"), pkgX)
				rr.Expect(showArgv(strings.Repeat("1", 16), srcFile), testutil.Reply{})
				rr.Expect(trailerArgv, testutil.Reply{})
			}
			rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
			rr.Expect(removeArgv, testutil.Reply{})
			f := newForge(nil, []forge.Comment{comment(9, readyBody)})
			res, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			rr.Done()
			if len(res.Facts) != 1 || res.Facts[0].Name != model.FactTestFirst || res.Facts[0].Pass != tc.pass {
				t.Errorf("OC-63: facts = %+v, want %s with pass %t", res.Facts, model.FactTestFirst, tc.pass)
			}
		})
	}
}

// TestRecheckFactsOC63 covers SCENARIOS OC-63: fanind recomputes the facts of a PR's current head without a review.
func TestRecheckFactsOC63(t *testing.T) {
	t.Run("OC-63_the_facts_of_the_current_head", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(logArgv, logOf([]string{testFile}, []string{srcFile}))
		f := newForge(nil)
		head, facts, err := newSetup(rr, f).reviewer().Facts(context.Background(), request())
		if err != nil {
			t.Fatalf("Facts: %v", err)
		}
		rr.Done()
		if head != headSHA {
			t.Errorf("OC-63: head = %q, want %q", head, headSHA)
		}
		want := []model.Fact{{Name: model.FactTestFirst, Pass: true, Reason: "tests first change in 111111111111, source in 222222222222, which comes later"}}
		if d := cmp.Diff(want, facts); d != "" {
			t.Errorf("OC-63: facts (-want +got):\n%s", d)
		}
	})
	t.Run("OC-63_an_unreadable_history_is_an_error", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(logArgv, testutil.Reply{ExitCode: 128, Stderr: "fatal: bad revision"})
		if _, _, err := newSetup(rr, newForge(nil)).reviewer().Facts(context.Background(), request()); err == nil {
			t.Fatal("OC-63: Facts = nil error, want the git failure")
		}
	})
	t.Run("OC-63_a_failed_fetch_is_an_error", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{ExitCode: 128, Stderr: "fatal: unable to access"})
		if _, _, err := newSetup(rr, newForge(nil)).reviewer().Facts(context.Background(), request()); err == nil {
			t.Fatal("OC-63: Facts = nil error, want the fetch failure")
		}
	})
	t.Run("OC-63_a_closed_PR_is_an_error", func(t *testing.T) {
		f := newForge(nil)
		f.pr.State = forge.StateClosed
		if _, _, err := newSetup(testutil.NewRecordingRunner(t), f).reviewer().Facts(context.Background(),
			request()); err == nil {
			t.Fatal("OC-63: Facts = nil error, want a closed PR refused")
		}
	})
}
