package gitea_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/gitea"
)

const comparePath = "GET /api/v1/repos/acme/widget/compare/main...feat/widget"

func commit(sha, message string) map[string]any {
	return map[string]any{keySHA: sha, keyCommit: map[string]any{keyMessage: message}}
}

func squash(t *testing.T) forge.MergeRequest {
	t.Helper()
	req, err := forge.NewSquash(forge.PR{Repo: repo, Number: number, Title: title, HeadBranch: headBranch, HeadSHA: headSHA},
		[]forge.Trailer{{Key: "Task-Id", Value: "t-1"}})
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestOpenBranch(t *testing.T) {
	t.Run("GT-1_opens_titled_by_the_oldest_commit_listing_every_commit", func(t *testing.T) {
		f := newFake(t)
		f.on(listPath, reply(http.StatusOK, []map[string]any{prWith(keyHead, map[string]any{keyRef: "other", keySHA: "1"})}))
		f.on(comparePath, reply(http.StatusOK, map[string]any{"total_commits": 2, "commits": []map[string]any{
			commit("222", "fix: handle the edge\n\nThe edge case.\n"),
			commit("111", "feat: add the widget\n"),
		}}))
		f.on(openPath, reply(http.StatusCreated, prWith("number", 43)))
		n, reused, err := f.client(t).OpenBranch(context.Background(), repo, baseBranch, headBranch)
		if err != nil || n != 43 || reused {
			t.Fatalf("OpenBranch = %d, %t, %v; want 43 opened", n, reused, err)
		}
		want := map[string]any{keyHead: headBranch, keyBase: baseBranch, "title": "feat: add the widget",
			"body": "- feat: add the widget\n- fix: handle the edge\n\nThe edge case.\n\n" + gitea.Footer}
		if diff := cmp.Diff(want, f.body(openPath)); diff != "" {
			t.Errorf("open body (-want +got):\n%s", diff)
		}
	})

	t.Run("GT-1_an_open_pr_for_the_branch_is_reused", func(t *testing.T) {
		f := newFake(t)
		f.on(listPath, reply(http.StatusOK, []map[string]any{prDoc()}))
		n, reused, err := f.client(t).OpenBranch(context.Background(), repo, baseBranch, headBranch)
		if err != nil || n != number || !reused {
			t.Fatalf("OpenBranch = %d, %t, %v; want 42 reused", n, reused, err)
		}
		if diff := cmp.Diff([]string{listPath}, f.callList()); diff != "" {
			t.Errorf("calls (-want +got):\n%s", diff)
		}
	})

	for _, branch := range []string{baseBranch, "", "feat/a b", "feat;rm", "-x", "/feat", "feat/", "a..b", "feat/$(id)"} {
		t.Run("GT-1_odd_or_base_branch_is_refused_"+branch, func(t *testing.T) {
			f := newFake(t)
			_, _, err := f.client(t).OpenBranch(context.Background(), repo, baseBranch, branch)
			if !errors.Is(err, forge.ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest", err)
			}
			if calls := f.callList(); len(calls) != 0 {
				t.Errorf("calls %v, want none", calls)
			}
		})
	}

	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
	}{
		{caseServerError, raw(http.StatusInternalServerError, "boom")},
		{caseBrokenJSON, raw(http.StatusOK, `[{"number":`)},
		{"unreadable_entry", reply(http.StatusOK, []map[string]any{prWith(keyState, "weird")})},
	} {
		t.Run("GT-1_unlistable_open_prs_are_an_error_never_a_second_pr_"+tc.name, func(t *testing.T) {
			f := newFake(t)
			f.on(listPath, tc.h)
			n, _, err := f.client(t).OpenBranch(context.Background(), repo, baseBranch, headBranch)
			if err == nil || n != 0 {
				t.Fatalf("OpenBranch = %d, %v; want an error", n, err)
			}
			if diff := cmp.Diff([]string{listPath}, f.callList()); diff != "" {
				t.Errorf("calls (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("GT-1_no_commits_beyond_base_opens_nothing", func(t *testing.T) {
		f := newFake(t)
		f.on(listPath, reply(http.StatusOK, []map[string]any{}))
		f.on(comparePath, reply(http.StatusOK, map[string]any{"total_commits": 0, "commits": []any{}}))
		if _, _, err := f.client(t).OpenBranch(context.Background(), repo, baseBranch, headBranch); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest", err)
		}
		if diff := cmp.Diff([]string{listPath, comparePath}, f.callList()); diff != "" {
			t.Errorf("calls (-want +got):\n%s", diff)
		}
	})
}

func TestOpen(t *testing.T) {
	t.Run("answer_without_number_is_unreadable", func(t *testing.T) {
		f := newFake(t)
		f.on(openPath, reply(http.StatusCreated, map[string]any{}))
		_, err := f.client(t).Open(context.Background(), forge.OpenRequest{Repo: repo, Head: headBranch, Base: baseBranch, Title: title})
		if !errors.Is(err, forge.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})

	t.Run("missing_field_fails_before_any_call", func(t *testing.T) {
		f := newFake(t)
		if _, err := f.client(t).Open(context.Background(), forge.OpenRequest{Repo: repo, Head: headBranch}); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest", err)
		}
		if calls := f.callList(); len(calls) != 0 {
			t.Errorf("calls %v, want none", calls)
		}
	})
}

func TestMerge(t *testing.T) {
	wantBody := func(whenGreen bool) map[string]any {
		b := map[string]any{"do": "squash", "merge_title_field": "feat: add the widget (#42)",
			"merge_message_field": "Task-Id: t-1", "head_commit_id": headSHA, "delete_branch_after_merge": true}
		if whenGreen {
			b["merge_when_checks_succeed"] = true
		}
		return b
	}

	t.Run("merge_intent_is_merge_when_checks_succeed", func(t *testing.T) {
		f := newFake(t)
		f.on(mergePath, raw(http.StatusCreated, ""))
		if err := f.client(t).EnableAutoMerge(context.Background(), squash(t)); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(wantBody(true), f.body(mergePath)); diff != "" {
			t.Errorf("merge body (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-6_squash_merge_deletes_the_branch", func(t *testing.T) {
		f := newFake(t)
		f.on(pullPath, reply(http.StatusOK, prDoc()))
		f.on(mergePath, raw(http.StatusOK, ""))
		if err := f.client(t).SquashMerge(context.Background(), squash(t)); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(wantBody(false), f.body(mergePath)); diff != "" {
			t.Errorf("merge body (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-6_a_merged_pr_is_success_without_a_merge", func(t *testing.T) {
		f := newFake(t)
		d := prWith(keyState, valClosed)
		d[keyMerged] = true
		f.on(pullPath, reply(http.StatusOK, d))
		if err := f.client(t).SquashMerge(context.Background(), squash(t)); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{pullPath}, f.callList()); diff != "" {
			t.Errorf("calls (-want +got):\n%s", diff)
		}
	})

	t.Run("a_closed_pr_is_not_open", func(t *testing.T) {
		f := newFake(t)
		f.on(pullPath, reply(http.StatusOK, prWith(keyState, valClosed)))
		if err := f.client(t).SquashMerge(context.Background(), squash(t)); !errors.Is(err, forge.ErrNotOpen) {
			t.Fatalf("err = %v, want ErrNotOpen", err)
		}
	})

	t.Run("MG-6_a_view_without_head_branch_stops_before_the_merge", func(t *testing.T) {
		f := newFake(t)
		f.on(pullPath, reply(http.StatusOK, prWith(keyHead, map[string]any{keySHA: headSHA})))
		if err := f.client(t).SquashMerge(context.Background(), squash(t)); !errors.Is(err, forge.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
		if diff := cmp.Diff([]string{pullPath}, f.callList()); diff != "" {
			t.Errorf("calls (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-6_a_head_that_moved_before_the_merge_is_not_merged", func(t *testing.T) {
		f := newFake(t)
		f.on(pullPath, reply(http.StatusOK, prWith(keyHead, map[string]any{keyRef: headBranch, keySHA: "fff999"})))
		if err := f.client(t).SquashMerge(context.Background(), squash(t)); !errors.Is(err, forge.ErrHeadMoved) {
			t.Fatalf("err = %v, want ErrHeadMoved", err)
		}
		if diff := cmp.Diff([]string{pullPath}, f.callList()); diff != "" {
			t.Errorf("calls (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-6_a_merge_refused_after_the_head_moved_is_head_moved", func(t *testing.T) {
		f := newFake(t)
		f.on(pullPath, sequence(reply(http.StatusOK, prDoc()),
			reply(http.StatusOK, prWith(keyHead, map[string]any{keyRef: headBranch, keySHA: "fff999"}))))
		f.on(mergePath, raw(http.StatusConflict, `{"message":"head out of date"}`))
		if err := f.client(t).SquashMerge(context.Background(), squash(t)); !errors.Is(err, forge.ErrHeadMoved) {
			t.Fatalf("err = %v, want ErrHeadMoved", err)
		}
		if diff := cmp.Diff([]string{pullPath, mergePath, pullPath}, f.callList()); diff != "" {
			t.Errorf("calls (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-6_a_refused_merge_on_a_pr_that_is_merged_is_success", func(t *testing.T) {
		f := newFake(t)
		d := prWith(keyState, valClosed)
		d[keyMerged] = true
		f.on(pullPath, sequence(reply(http.StatusOK, prDoc()), reply(http.StatusOK, d)))
		f.on(mergePath, raw(http.StatusInternalServerError, "\x00\xff junk"))
		if err := f.client(t).SquashMerge(context.Background(), squash(t)); err != nil {
			t.Fatalf("err = %v, want nil: the PR is merged", err)
		}
	})

	t.Run("a_refused_merge_is_an_error", func(t *testing.T) {
		f := newFake(t)
		f.on(pullPath, reply(http.StatusOK, prDoc()))
		f.on(mergePath, raw(http.StatusMethodNotAllowed, `{"message":"not mergeable"}`))
		if err := f.client(t).SquashMerge(context.Background(), squash(t)); err == nil || errors.Is(err, forge.ErrHeadMoved) {
			t.Fatalf("err = %v, want the refusal", err)
		}
	})

	t.Run("MG-20_a_merge_without_a_head_is_ErrNoHead_before_any_call", func(t *testing.T) {
		f := newFake(t)
		bad := squash(t)
		bad.HeadSHA = ""
		c := f.client(t)
		for _, err := range []error{c.SquashMerge(context.Background(), bad), c.EnableAutoMerge(context.Background(), bad)} {
			if !errors.Is(err, forge.ErrNoHead) || !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("err = %v, want ErrNoHead and ErrInvalidRequest", err)
			}
		}
		if calls := f.callList(); len(calls) != 0 {
			t.Errorf("calls %v, want none", calls)
		}
	})
}

func TestPostStatus(t *testing.T) {
	const path = "POST /api/v1/repos/acme/widget/statuses/abc123def456"
	t.Run("posts_the_status", func(t *testing.T) {
		f := newFake(t)
		f.on(path, raw(http.StatusCreated, "{}"))
		st := forge.Status{Repo: repo, SHA: headSHA, Context: review, State: forge.StatusSuccess, Description: "approved",
			TargetURL: "https://git.example.com/acme/widget/pulls/42#c1"}
		if err := f.client(t).PostStatus(context.Background(), st); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{keyState: valSuccess, keyContext: review, "description": "approved",
			"target_url": "https://git.example.com/acme/widget/pulls/42#c1"}
		if diff := cmp.Diff(want, f.body(path)); diff != "" {
			t.Errorf("status body (-want +got):\n%s", diff)
		}
	})

	t.Run("unknown_state_fails_before_any_call", func(t *testing.T) {
		f := newFake(t)
		err := f.client(t).PostStatus(context.Background(), forge.Status{Repo: repo, SHA: headSHA, Context: review, State: "green"})
		if !errors.Is(err, forge.ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest", err)
		}
		if calls := f.callList(); len(calls) != 0 {
			t.Errorf("calls %v, want none", calls)
		}
	})
}

func TestDeleteBranch(t *testing.T) {
	const path = "DELETE /api/v1/repos/acme/widget/branches/feat/widget"
	t.Run("deletes_a_branch_with_slashes", func(t *testing.T) {
		f := newFake(t)
		f.on(path, raw(http.StatusNoContent, ""))
		if err := f.client(t).DeleteBranch(context.Background(), repo, headBranch); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a_gone_branch_is_not_found", func(t *testing.T) {
		f := newFake(t)
		f.on(path, raw(http.StatusNotFound, `{"message":"branch not found"}`))
		if err := f.client(t).DeleteBranch(context.Background(), repo, headBranch); !errors.Is(err, forge.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestPostsAreScrubbed(t *testing.T) {
	const dirty = "built in /ho" + "me/andy/dev/x on 192." + "168.1.5 for git.example.com, see https://git.example.com/acme/widget/pulls/42"
	sc, err := forge.NewScrubber(forge.ScrubConfig{Hosts: []string{"ci.example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("FG-1_open_scrubs_title_and_body", func(t *testing.T) {
		f := newFake(t)
		f.on(openPath, reply(http.StatusCreated, prWith("number", 43)))
		req := forge.OpenRequest{Repo: repo, Head: headBranch, Base: baseBranch, Title: "fix ~/x on ci.example.com", Body: dirty}
		if _, err := f.client(t, gitea.WithScrubber(sc)).Open(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		got := f.body(openPath)
		wantBody := "built in <path> on <private-ip> for git.example.com, see https://git.example.com/acme/widget/pulls/42"
		if got["title"] != "fix <home> on <host>" || got["body"] != wantBody {
			t.Errorf("open body = %v, want the scrubbed title and body", got)
		}
	})
	t.Run("FG-1_status_description_is_scrubbed", func(t *testing.T) {
		const path = "POST /api/v1/repos/acme/widget/statuses/abc123def456"
		f := newFake(t)
		f.on(path, raw(http.StatusCreated, "{}"))
		st := forge.Status{Repo: repo, SHA: headSHA, Context: review, State: forge.StatusFailure, Description: "see /srv/x/log"}
		if err := f.client(t).PostStatus(context.Background(), st); err != nil {
			t.Fatal(err)
		}
		if got := f.body(path)["description"]; got != "see <path>" {
			t.Errorf("description = %v, want the scrubbed text", got)
		}
	})
}

const keyTitle = "title"

func TestSetTitle(t *testing.T) {
	const patchPath = "PATCH /api/v1/repos/acme/widget/pulls/42"
	t.Run("PH-1_patches_the_title", func(t *testing.T) {
		f := newFake(t)
		f.on(patchPath, reply(http.StatusCreated, prDoc()))
		if err := f.client(t).SetTitle(context.Background(), repo, number, title); err != nil {
			t.Fatalf("SetTitle = %v", err)
		}
		if diff := cmp.Diff(map[string]any{keyTitle: title}, f.body(patchPath)); diff != "" {
			t.Errorf("patch body (-want +got):\n%s", diff)
		}
	})
	t.Run("PH-1_an_empty_title_fails_before_any_call", func(t *testing.T) {
		f := newFake(t)
		if err := f.client(t).SetTitle(context.Background(), repo, number, ""); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest", err)
		}
		if calls := f.callList(); len(calls) != 0 {
			t.Errorf("calls %v, want none", calls)
		}
	})
}

// see SCENARIOS RH-43
func TestSetTextRH43(t *testing.T) {
	const (
		patchPath = "PATCH /api/v1/repos/acme/widget/pulls/42"
		text      = "why"
	)
	for name, tc := range map[string]struct {
		title string
		want  map[string]any
	}{
		"RH-43_body_and_title_in_one_call": {title, map[string]any{keyTitle: title, "body": text}},
		"RH-43_no_title_keeps_the_title":   {"", map[string]any{"body": text}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			f.on(patchPath, reply(http.StatusCreated, prDoc()))
			if err := f.client(t).SetText(t.Context(), repo, number, tc.title, text); err != nil {
				t.Fatalf("SetText = %v", err)
			}
			if diff := cmp.Diff(tc.want, f.body(patchPath)); diff != "" {
				t.Errorf("patch body (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("RH-43_a_refused_edit_is_an_error", func(t *testing.T) {
		f := newFake(t)
		f.on(patchPath, reply(http.StatusNotFound, map[string]any{"message": "not found"}))
		if err := f.client(t).SetText(t.Context(), repo, number, "", text); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("RH-43_an_invalid_request_fails_before_any_call", func(t *testing.T) {
		f := newFake(t)
		c := f.client(t)
		for _, err := range []error{c.SetText(t.Context(), repo, number, title, " "),
			c.SetText(t.Context(), repo, 0, title, text), c.SetText(t.Context(), "noslash", number, title, text)} {
			if !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("err = %v, want ErrInvalidRequest", err)
			}
		}
		if calls := f.callList(); len(calls) != 0 {
			t.Errorf("calls %v, want none", calls)
		}
	})
}

func TestClosePR(t *testing.T) {
	const (
		commentPath = "POST /api/v1/repos/acme/widget/issues/42/comments"
		patchPath   = "PATCH /api/v1/repos/acme/widget/pulls/42"
		why         = "Closed by fanin: task t1 ended as canceled without a merge."
	)
	t.Run("PC-1_comments_then_closes_the_pr", func(t *testing.T) {
		f := newFake(t)
		f.on(commentPath, reply(http.StatusCreated, map[string]any{}))
		f.on(patchPath, reply(http.StatusCreated, prDoc()))
		if err := f.client(t).ClosePR(context.Background(), repo, number, why); err != nil {
			t.Fatalf("ClosePR = %v", err)
		}
		if got := f.body(commentPath)["body"]; got != why {
			t.Errorf("comment body = %v, want %q", got, why)
		}
		if got := f.body(patchPath)["state"]; got != "closed" {
			t.Errorf("state = %v, want closed", got)
		}
	})
	t.Run("PC-1_an_empty_comment_fails_before_any_call", func(t *testing.T) {
		f := newFake(t)
		if err := f.client(t).ClosePR(context.Background(), repo, number, ""); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest", err)
		}
		if calls := f.callList(); len(calls) != 0 {
			t.Errorf("calls %v, want none", calls)
		}
	})
}
