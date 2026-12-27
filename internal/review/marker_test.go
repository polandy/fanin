package review_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// by is c posted by login.
func by(login string, c forge.Comment) forge.Comment {
	c.Login = login
	return c
}

// byApp is c posted by an app in the name of its login.
func byApp(c forge.Comment) forge.Comment {
	c.App = true
	return c
}

// markedLate is a fakeForge whose thread also holds what late makes of the marker of the newest run.
type markedLate struct {
	*fakeForge
	late func(marker string) []forge.Comment
}

func (f markedLate) Comments(ctx context.Context, r string, n int) ([]forge.Comment, error) {
	list, err := f.fakeForge.Comments(ctx, r, n)
	if f.marker == "" {
		return list, err
	}
	return append(list, f.late(f.marker)...), err
}

// see SCENARIOS OC-82
func TestReviewTakesOnlyItsOwnCommentOC82(t *testing.T) {
	mark := func(m, body string) string { return strings.Replace(body, "\n", "\n"+m+"\n", 1) }
	forged := map[string]func(m string) []forge.Comment{
		"OC-82_a_later_ready_of_another_login_without_the_marker": func(string) []forge.Comment {
			return []forge.Comment{by("stranger", comment(10, readyBody))}
		},
		"OC-82_a_later_ready_of_another_login_with_the_marker": func(m string) []forge.Comment {
			return []forge.Comment{by("stranger", comment(10, mark(m, readyBody)))}
		},
		"OC-82_a_later_ready_of_the_same_login_without_the_marker": func(string) []forge.Comment {
			return []forge.Comment{comment(10, readyBody)}
		},
		"OC-82_a_later_ready_an_app_posts_as_the_same_login_with_the_marker": func(m string) []forge.Comment {
			return []forge.Comment{byApp(comment(10, mark(m, readyBody)))}
		},
		"OC-82_a_later_ready_without_a_login": func(m string) []forge.Comment {
			return []forge.Comment{by("", comment(10, mark(m, readyBody)))}
		},
	}
	for name, late := range forged {
		t.Run(name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			scriptOK(rr, testutil.Reply{Stdout: okJSON})
			f := newForge(nil, []forge.Comment{comment(9, notReadyBody)})
			s := newSetup(rr, f)
			got, err := s.reviewerOn(markedLate{f, late}).Review(context.Background(), request())
			if err != nil || got.Verdict != review.NotReady {
				t.Fatalf("Review = %+v, %v; want the reviewer's not ready", got, err)
			}
			rr.Done()
			if st := f.posted(); len(st) != 1 || st[0].State != forge.StatusFailure {
				t.Errorf("statuses = %+v, want one failure", st)
			}
			if r := headGate(t, f); r.Verdict != gate.Red {
				t.Errorf("gate = %s, want RED", r)
			}
		})
	}

	t.Run("OC-82_a_marker_copied_into_a_second_comment_is_not_ready", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, notReadyBody)}, []forge.Comment{comment(9, notReadyBody+"\n")})
		copied := func(m string) []forge.Comment { return []forge.Comment{comment(10, mark(m, readyBody))} }
		got, err := newSetup(rr, f).reviewerOn(markedLate{f, copied}).Review(context.Background(), request())
		if err != nil || got.Verdict != review.NotReady {
			t.Errorf("Review = %+v, %v; want the reviewer's not ready", got, err)
		}
		rr.Done()
		if st := f.posted(); len(st) != 1 || st[0].State != forge.StatusFailure {
			t.Errorf("statuses = %+v, want one failure", st)
		}
		if p := promptOf(t, rr, 1); !strings.Contains(p, "exactly one may carry it") || !strings.Contains(p, `"id":"B1"`) {
			t.Errorf("the retry names neither the second comment nor the first answer's blocker:\n%s", p)
		}
	})

	t.Run("OC-82_a_run_whose_comment_lacks_the_marker_gives_no_verdict", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		f.noMarks = true
		_, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if !errors.Is(err, review.ErrNoComment) || !strings.Contains(err.Error(), reviewLogin) {
			t.Errorf("err = %v, want review.ErrNoComment that names the login", err)
		}
		rr.Done()
		if st := f.posted(); len(st) != 0 {
			t.Errorf("statuses = %+v, want none", st)
		}
	})

	t.Run("OC-82_each_try_has_a_marker_of_its_own", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, noBlockBody)}, []forge.Comment{comment(9, readyBody)})
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		one, two := markerLine.FindString(promptOf(t, rr, 0)), markerLine.FindString(promptOf(t, rr, 1))
		if one == "" || two == "" || one == two {
			t.Errorf("markers %q and %q, want two different ones", one, two)
		}
	})
}

// see SCENARIOS OC-82
func TestReviewKeepsItsMarkerOC82(t *testing.T) {
	t.Run("OC-82_a_ready_review_leaves_the_marker_out_of_log_and_result", func(t *testing.T) {
		var logs bytes.Buffer
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(old) })
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, "first words\n"+readyBody)})
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if !strings.Contains(logs.String(), review.ReviewPreambleDropped) {
			t.Fatalf("log = %q, want the dropped preamble", logs.String())
		}
		if s := logs.String() + got.Text; strings.Contains(s, "fanin-review-run") {
			t.Errorf("the marker is in the log or the result: %s", s)
		}
	})
	t.Run("OC-82_a_failed_run_that_quotes_the_marker_leaves_it_out_of_the_error", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect(removeArgv, testutil.Reply{})
		s := newSetup(rr, newForge(nil))
		s.runner.(*instructionGit).echo = true
		_, err := s.reviewer().Review(context.Background(), request())
		if err == nil || !strings.Contains(err.Error(), "I was told") || strings.Contains(err.Error(), "fanin-review-run") {
			t.Errorf("err = %v, want the run's output without the marker", err)
		}
	})
}

// see SCENARIOS OC-82
func TestReviewLoginOC82(t *testing.T) {
	failed := errors.New("gh: not logged in")
	for name, tc := range map[string]struct {
		login string
		fail  error
		want  error
	}{
		"OC-82_an_unreadable_login_runs_no_review":  {fail: failed, want: failed},
		"OC-82_an_answer_without_a_login_is_no_run": {login: " ", want: review.ErrUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			scriptOK(rr)
			f := newForge(nil, []forge.Comment{comment(9, readyBody)})
			s := newSetup(rr, f)
			g := s.runner.(*instructionGit)
			g.login, g.loginErr = tc.login, tc.fail
			if _, err := s.reviewer().Review(context.Background(), request()); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			rr.Done()
			if st := f.posted(); len(st) != 0 {
				t.Errorf("statuses = %+v, want none", st)
			}
		})
	}
}
