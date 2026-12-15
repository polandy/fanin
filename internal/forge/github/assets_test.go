package github_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	assetsBranch = "assets/pr-42-widget"
	tipSHA       = "1111111111111111111111111111111111111111"
	tipTree      = "2222222222222222222222222222222222222222"
	blobA        = "3333333333333333333333333333333333333333"
	blobB        = "4444444444444444444444444444444444444444"
	newTree      = "5555555555555555555555555555555555555555"
	newCommit    = "6666666666666666666666666666666666666666"
	notFound     = "gh: Not Found (HTTP 404)"
	methodPost   = "POST"
	badCreds     = "HTTP 401: Bad credentials"
)

func assetsReq() forge.AssetsRequest {
	return forge.AssetsRequest{Repo: repo, Branch: assetsBranch, Message: "images of PR #42",
		Files: []forge.AssetFile{{Name: "a.png", Data: []byte("A")}, {Name: "b c.jpg", Data: []byte("B")}}}
}

func post(path string) []string {
	return []string{"gh", api, flagMethod, methodPost, path, "--input", "-"}
}

func sha(s string) testutil.Reply { return testutil.Reply{Stdout: `{"sha":"` + s + `"}`} }

// expectWrites scripts the blobs, the tree and the commit after the branch read.
func expectWrites(r *testutil.RecordingRunner) {
	r.Expect(post("repos/acme/widget/git/blobs"), sha(blobA))
	r.Expect(post("repos/acme/widget/git/blobs"), sha(blobB))
	r.Expect(post("repos/acme/widget/git/trees"), sha(newTree))
	r.Expect(post("repos/acme/widget/git/commits"), sha(newCommit))
}

func stdin(t *testing.T, r *testutil.RecordingRunner, i int) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(r.Calls()[i].Stdin, &v); err != nil {
		t.Fatalf("stdin of call %d: %v", i, err)
	}
	return v
}

// TestPushAssets covers SCENARIOS AF-6 and AF-8 on GitHub: one commit on the assets branch, raw URLs at it.
func TestPushAssets(t *testing.T) {
	ref := []string{"gh", api, "repos/acme/widget/git/ref/heads/" + assetsBranch}
	wantURLs := []string{
		"https://raw.githubusercontent.com/acme/widget/" + newCommit + "/a.png",
		"https://raw.githubusercontent.com/acme/widget/" + newCommit + "/b%20c.jpg",
	}
	t.Run("AF-6_new_branch_gets_a_root_commit", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(ref, testutil.Reply{Stderr: notFound, ExitCode: 1})
		expectWrites(r)
		r.Expect(post("repos/acme/widget/git/refs"), testutil.Reply{Stdout: `{}`})
		got, err := c.PushAssets(t.Context(), assetsReq())
		if err != nil {
			t.Fatalf("PushAssets: %v", err)
		}
		if diff := cmp.Diff(forge.AssetsResult{Commit: newCommit, URLs: wantURLs}, got); diff != "" {
			t.Errorf("result (-want +got):\n%s", diff)
		}
		if blob := stdin(t, r, 1); blob["content"] != "QQ==" || blob["encoding"] != "base64" {
			t.Errorf("blob body = %v, want base64 of A", blob)
		}
		if tree := stdin(t, r, 3); tree["base_tree"] != nil {
			t.Errorf("tree body = %v, want no base_tree on a new branch", tree)
		}
		if commit := stdin(t, r, 4); len(commit["parents"].([]any)) != 0 {
			t.Errorf("commit body = %v, want no parents", commit)
		}
		if newRef := stdin(t, r, 5); newRef["ref"] != "refs/heads/"+assetsBranch || newRef["sha"] != newCommit {
			t.Errorf("ref body = %v", newRef)
		}
	})
	t.Run("AF-6_existing_branch_gets_a_child_commit", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(ref, testutil.Reply{Stdout: `{"object":{"sha":"` + tipSHA + `"}}`})
		r.Expect([]string{"gh", api, "repos/acme/widget/git/commits/" + tipSHA},
			testutil.Reply{Stdout: `{"tree":{"sha":"` + tipTree + `"}}`})
		expectWrites(r)
		r.Expect([]string{"gh", api, flagMethod, "PATCH", "repos/acme/widget/git/refs/heads/" + assetsBranch, "--input", "-"},
			testutil.Reply{Stdout: `{}`})
		if _, err := c.PushAssets(t.Context(), assetsReq()); err != nil {
			t.Fatalf("PushAssets: %v", err)
		}
		if tree := stdin(t, r, 4); tree["base_tree"] != tipTree {
			t.Errorf("tree body = %v, want base_tree %s", tree, tipTree)
		}
		if commit := stdin(t, r, 5); cmp.Diff([]any{tipSHA}, commit["parents"]) != "" {
			t.Errorf("commit body = %v, want parent %s", commit, tipSHA)
		}
		if upd := stdin(t, r, 6); upd["force"] != false || upd["sha"] != newCommit {
			t.Errorf("update body = %v, want a fast-forward to %s", upd, newCommit)
		}
	})
	t.Run("AF-8_failures_are_errors", func(t *testing.T) {
		cases := []struct {
			name   string
			script func(r *testutil.RecordingRunner)
			want   error
		}{
			{"branch_read_denied", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stderr: "HTTP 403: Resource not accessible", ExitCode: 1})
			}, forge.ErrAuth},
			{"unreadable_ref", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stdout: `{"object":{}}`})
			}, forge.ErrUnreadable},
			{"commit_read_fails", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stdout: `{"object":{"sha":"` + tipSHA + `"}}`})
				r.Expect([]string{"gh", api, "repos/acme/widget/git/commits/" + tipSHA}, testutil.Reply{Stderr: netStderr, ExitCode: 1})
			}, forge.ErrNetwork},
			{"unreadable_tree", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stdout: `{"object":{"sha":"` + tipSHA + `"}}`})
				r.Expect([]string{"gh", api, "repos/acme/widget/git/commits/" + tipSHA}, testutil.Reply{Stdout: `{}`})
			}, forge.ErrUnreadable},
			{"blob_fails", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stderr: notFound, ExitCode: 1})
				r.Expect(post("repos/acme/widget/git/blobs"), testutil.Reply{Stderr: netStderr, ExitCode: 1})
			}, forge.ErrNetwork},
			{"blob_without_sha", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stderr: notFound, ExitCode: 1})
				r.Expect(post("repos/acme/widget/git/blobs"), testutil.Reply{Stdout: `{}`})
			}, forge.ErrUnreadable},
			{"tree_fails", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stderr: notFound, ExitCode: 1})
				r.Expect(post("repos/acme/widget/git/blobs"), sha(blobA))
				r.Expect(post("repos/acme/widget/git/blobs"), sha(blobB))
				r.Expect(post("repos/acme/widget/git/trees"), testutil.Reply{Stderr: netStderr, ExitCode: 1})
			}, forge.ErrNetwork},
			{"commit_fails", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stderr: notFound, ExitCode: 1})
				r.Expect(post("repos/acme/widget/git/blobs"), sha(blobA))
				r.Expect(post("repos/acme/widget/git/blobs"), sha(blobB))
				r.Expect(post("repos/acme/widget/git/trees"), sha(newTree))
				r.Expect(post("repos/acme/widget/git/commits"), testutil.Reply{Stderr: netStderr, ExitCode: 1})
			}, forge.ErrNetwork},
			{"ref_update_refused", func(r *testutil.RecordingRunner) {
				r.Expect(ref, testutil.Reply{Stderr: notFound, ExitCode: 1})
				expectWrites(r)
				r.Expect(post("repos/acme/widget/git/refs"), testutil.Reply{Stderr: badCreds, ExitCode: 1})
			}, forge.ErrAuth},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, r := newClient(t)
				tc.script(r)
				if _, err := c.PushAssets(t.Context(), assetsReq()); !errors.Is(err, tc.want) {
					t.Errorf("err = %v, want %v", err, tc.want)
				}
			})
		}
	})
	t.Run("AF-8_incomplete_request_calls_nothing", func(t *testing.T) {
		c, _ := newClient(t)
		if _, err := c.PushAssets(t.Context(), forge.AssetsRequest{Repo: repo}); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}
