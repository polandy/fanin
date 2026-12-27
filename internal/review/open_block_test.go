package review_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	readyLine    = "Merge readiness: Ready"
	notReadyLine = "Merge readiness: Not ready"
	// cleanClone is the state of a sandbox clone on the head without changes.
	cleanClone = headSHA + "\n"
	// flipBody is a not ready review whose blocker block never closes and quotes a ready verdict.
	flipBody = "## PR quality review\n\n**Merge readiness: Not ready**\n\n```fanin-findings\n[]\n```\n\n```fanin-blockers\n[" +
		openBlocker + "]\nOnce B1 is fixed: " + readyLine
	// openReadyBody is a review whose only verdict stands in a blocker block that never closes.
	openReadyBody = "## PR quality review\n\n```fanin-findings\n[]\n```\n\n```fanin-blockers\n[" + openBlocker + "]\n" + readyLine
	// badBlockersBody is a ready review whose closed blocker block is no JSON.
	badBlockersBody = "## PR quality review\n\n```fanin-findings\n[]\n```\n\n```fanin-blockers\n[" + openBlocker + ",]\n```\n\n" +
		readyLine
)

// TestNoFormIsNewlyReadyOC82 lists what each form of a review comment read as before OC-82 (was) and what it reads as
// now (want). None may be Ready now that was not Ready before.
// see SCENARIOS OC-82
func TestNoFormIsNewlyReadyOC82(t *testing.T) {
	const (
		none = review.Verdict("")
		yes  = review.Ready
		no   = review.NotReady
	)
	lines := map[review.Verdict]string{none: "Text.", yes: readyLine, no: notReadyLine}
	headers := map[string]string{"own_line": "## PR quality review\n", "after_text": "Done. ## PR quality review\n", "no": ""}
	for _, tc := range []struct {
		closed                bool
		before, inside, after review.Verdict
		was, want             review.Verdict
	}{
		{true, none, none, none, none, none}, {true, none, none, yes, yes, yes}, {true, none, none, no, no, no},
		{true, none, yes, none, none, none}, {true, none, yes, yes, yes, yes}, {true, none, yes, no, no, no},
		{true, none, no, none, none, none}, {true, none, no, yes, yes, yes}, {true, none, no, no, no, no},
		{true, yes, none, none, yes, yes}, {true, yes, none, yes, yes, yes}, {true, yes, none, no, no, no},
		{true, yes, yes, none, yes, yes}, {true, yes, yes, yes, yes, yes}, {true, yes, yes, no, no, no},
		{true, yes, no, none, yes, yes}, {true, yes, no, yes, yes, yes}, {true, yes, no, no, no, no},
		{true, no, none, none, no, no}, {true, no, none, yes, yes, yes}, {true, no, none, no, no, no},
		{true, no, yes, none, no, no}, {true, no, yes, yes, yes, yes}, {true, no, yes, no, no, no},
		{true, no, no, none, no, no}, {true, no, no, yes, yes, yes}, {true, no, no, no, no, no},
		// A block that never closes: what follows its first line may be data or prose.
		{false, none, none, none, none, none}, {false, none, none, yes, none, none}, {false, none, none, no, none, no},
		{false, none, yes, none, none, none}, {false, none, yes, yes, none, none}, {false, none, yes, no, none, no},
		{false, none, no, none, none, no}, {false, none, no, yes, none, no}, {false, none, no, no, none, no},
		{false, yes, none, none, yes, none}, {false, yes, none, yes, yes, none}, {false, yes, none, no, yes, no},
		{false, yes, yes, none, yes, none}, {false, yes, yes, yes, yes, none}, {false, yes, yes, no, yes, no},
		{false, yes, no, none, yes, no}, {false, yes, no, yes, yes, no}, {false, yes, no, no, yes, no},
		{false, no, none, none, no, no}, {false, no, none, yes, no, no}, {false, no, none, no, no, no},
		{false, no, yes, none, no, no}, {false, no, yes, yes, no, no}, {false, no, yes, no, no, no},
		{false, no, no, none, no, no}, {false, no, no, yes, no, no}, {false, no, no, no, no, no},
	} {
		if tc.want == yes && tc.was != yes {
			t.Errorf("row %+v is newly ready", tc)
		}
		for headed, header := range headers {
			// The last one repeats the header in the block, which changes nothing.
			for _, in := range []struct{ mark, again string }{{}, {mark: "<!-- fanin-review-run: ABC -->\n"},
				{again: "## PR quality review\n"}} {
				if headed == "no" && in.again != "" {
					continue
				}
				for _, fence := range []string{review.FindingsFence, review.BlockersFence} {
					end := ""
					if tc.closed {
						end = "```\n"
					}
					body := header + in.mark + lines[tc.before] + "\n```" + fence + "\n" + in.again + lines[tc.inside] + "\n" + end + lines[tc.after]
					want := tc.want
					if headed == "no" {
						want = none
					}
					got, _, err := review.Parse(body)
					if got != want || (err == nil) != (want != none) || err != nil && !errors.Is(err, review.ErrUnreadable) {
						t.Errorf("OC-82_header_%s: Parse = %q, %v; want %q for\n%s", headed, got, err, want, body)
					}
				}
			}
		}
	}
	for name, body := range map[string]string{
		"a_header_in_the_open_block":           "```fanin-blockers\n## PR quality review\n" + readyLine,
		"a_header_after_text_in_an_open_block": "```fanin-blockers\nSee ## PR quality review\n" + readyLine,
	} {
		if got, _, err := review.Parse(body); !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("OC-82_%s: Parse = %q, %v; want it unreadable", name, got, err)
		}
	}
	quoted := "```fanin-findings\nSee ## PR quality review\n```\n" + notReadyLine + "\n```fanin-blockers\n## PR quality review\n"
	if got, _, err := review.Parse(quoted); got != no {
		t.Errorf("OC-82_a_header_quoted_in_a_closed_block: Parse = %q, %v; want not ready", got, err)
	}
	if got, _, err := review.Parse(strings.Replace(flipBody, "Once B1", "## PR quality review\nOnce B1", 1)); got != no {
		t.Errorf("OC-82_a_header_in_the_open_block_hides_no_not_ready: Parse = %q, %v; want not ready", got, err)
	}
}

// see SCENARIOS OC-82, OC-85
func TestOpenBlockNeverPassesOC82(t *testing.T) {
	t.Run("OC-73_a_marked_not_ready_with_a_ready_in_its_open_block_is_not_corrected_to_ready", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, flipBody)}, []forge.Comment{comment(9, readyBody)})
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.NotReady || headGate(t, f).Verdict != gate.Red {
			t.Errorf("Review = %q, %v; want not ready and a red gate", got.Verdict, err)
		}
	})
	for name, body := range map[string]string{"a_ready_in_its_open_block": flipBody, "a_malformed_blocker_block": badBlockersBody} {
		t.Run("OC-85_an_unmarked_review_with_"+name+"_is_kept_when_its_comment_is_edited_to_ready", func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Err: runtime.ErrTimeout})
			f := newForge(nil, []forge.Comment{comment(8, body)})
			f.noMarks = true
			f.postErr = forge.ErrNetwork
			s := newSetup(rr, f)
			s.texts = review.Texts(t.TempDir())
			if _, err := s.reviewer().Review(context.Background(), request()); err == nil {
				t.Fatal("the review whose status post failed gave no error")
			}
			s, _ = againOn(t, s.texts, []forge.Comment{comment(8, readyBody+"\n\n")}, readyBody, 2)
			got, err := s.reviewer().Review(context.Background(), request())
			if err != nil || got.Verdict != review.NotReady {
				t.Errorf("Review = %q, %v; want not ready", got.Verdict, err)
			}
		})
	}
	for name, body := range map[string]string{
		"a_ready_in_its_open_block": flipBody,
		"an_inline_header_and_another_in_its_open_block": "I checked the diff.## PR quality review\n\n- x.go:3 loses data.\n\n" +
			notReadyLine + "\n\n```fanin-blockers\n[" + openBlocker + "]\n## PR quality review\n" + readyLine,
	} {
		t.Run("OC-82_an_opencode_not_ready_with_"+name+"_is_not_ready", func(t *testing.T) {
			r, f, oc := ocRig(t)
			expectDiff(r, "d\n", cleanClone)
			r.Expect(ocRun, testutil.Reply{Stdout: textEvents(body)})
			r.Expect(ocState, testutil.Reply{Stdout: cleanClone})
			res, err := oc.Review(t.Context(), ocRequest())
			if err != nil || res.Verdict != review.NotReady {
				t.Errorf("Review = %q, %v; want not ready", res.Verdict, err)
			}
			if st := f.posted(); len(st) != 1 || st[0].State != forge.StatusFailure {
				t.Errorf("statuses = %+v, want one failure", st)
			}
		})
	}
	t.Run("OC-82_an_opencode_ready_only_in_an_open_block_is_unreadable", func(t *testing.T) {
		r, f, oc := ocRig(t)
		expectDiff(r, "d\n", cleanClone)
		for range review.MaxTries {
			r.Expect(ocRun, testutil.Reply{Stdout: textEvents(openReadyBody)})
			r.Expect(ocState, testutil.Reply{Stdout: cleanClone})
		}
		if res, err := oc.Review(t.Context(), ocRequest()); !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("Review = %q, %v; want ErrUnreadable", res.Verdict, err)
		}
		if len(f.posted()) != 0 {
			t.Errorf("statuses = %+v, want none", f.posted())
		}
	})
}
