package primages

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	proj      = "alpha"
	runBranch = "feat/948-Hosts_PR images"
	testToken = "run-secret"
	commitSHA = "c0ffee"
)

var png = []byte("\x89PNG\r\n\x1a\nrest")

// fakeRuns answers every token check with the run and task, or err.
type fakeRuns struct{ err error }

func (f fakeRuns) Current(context.Context, model.RunID, string) (model.Run, model.Task, error) {
	return model.Run{ID: "r1", TaskID: "t1", Branch: runBranch}, model.Task{ID: "t1", Project: proj}, f.err
}

// fakeForge records the push and answers with head, urls and the errors set.
type fakeForge struct {
	head            string
	headErr, putErr error
	urls            []string
	got             []forge.AssetsRequest
}

func (f *fakeForge) HeadBranch(context.Context, config.Project, int) (string, error) {
	return f.head, f.headErr
}

func (f *fakeForge) PushAssets(_ context.Context, _ config.Project, req forge.AssetsRequest) (forge.AssetsResult, error) {
	f.got = append(f.got, req)
	return forge.AssetsResult{Commit: commitSHA, URLs: f.urls}, f.putErr
}

func newService(t *testing.T, runs Runs, f *fakeForge) *Service {
	t.Helper()
	svc, err := New(Deps{Runs: runs, Config: config.Config{Projects: []config.Project{{Name: proj}}}, Forge: f})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func upload(names ...string) faninmcp.PRImagesUpload {
	up := faninmcp.PRImagesUpload{PR: 7}
	for _, n := range names {
		up.Images = append(up.Images, faninmcp.PRImage{Name: n, Content: png})
	}
	return up
}

// TestPush covers SCENARIOS AF-6, AF-7 and AF-8 in fanind.
func TestPush(t *testing.T) {
	ctx := context.Background()
	t.Run("AF-6_pushes_to_the_assets_branch_and_answers_the_urls", func(t *testing.T) {
		f := &fakeForge{head: runBranch, urls: []string{"https://raw/a.png", "https://raw/b.png"}}
		got, err := newService(t, fakeRuns{}, f).Push(ctx, "r1", testToken, upload("a.png", "b.png"))
		if err != nil {
			t.Fatalf("Push: %v", err)
		}
		want := faninmcp.PRImagesAnswer{Branch: "assets/pr-7-948-hosts-pr-images", Commit: commitSHA,
			Images: []faninmcp.PRImageURL{{Name: "a.png", URL: "https://raw/a.png"}, {Name: "b.png", URL: "https://raw/b.png"}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("answer (-want +got):\n%s", diff)
		}
		wantReq := []forge.AssetsRequest{{Branch: want.Branch, Message: "assets: images of PR #7 (task t1)",
			Files: []forge.AssetFile{{Name: "a.png", Data: png}, {Name: "b.png", Data: png}}}}
		if diff := cmp.Diff(wantReq, f.got); diff != "" {
			t.Errorf("push (-want +got):\n%s", diff)
		}
	})
	cases := []struct {
		name string
		runs Runs
		f    *fakeForge
		in   faninmcp.PRImagesUpload
		want error
	}{
		{"AF-7_wrong_token", fakeRuns{err: report.ErrToken}, &fakeForge{head: runBranch}, upload("a.png"), report.ErrToken},
		{"AF-7_no_pr", fakeRuns{}, &fakeForge{head: runBranch}, faninmcp.PRImagesUpload{Images: upload("a.png").Images}, faninmcp.ErrPRImage},
		{"AF-7_non_image", fakeRuns{}, &fakeForge{head: runBranch}, upload("a.txt"), faninmcp.ErrPRImage},
		{"AF-7_too_many", fakeRuns{}, &fakeForge{head: runBranch},
			upload("1.png", "2.png", "3.png", "4.png", "5.png", "6.png", "7.png", "8.png", "9.png", "10.png", "11.png"), faninmcp.ErrPRImage},
		{"AF-7_pr_of_another_branch", fakeRuns{}, &fakeForge{head: "feat/other"}, upload("a.png"), ErrNotOwn},
		{"AF-7_forge_without_assets", fakeRuns{}, &fakeForge{head: runBranch, putErr: forge.ErrNoAssets}, upload("a.png"),
			faninmcp.ErrPRImage},
		{"AF-8_unreadable_head", fakeRuns{}, &fakeForge{headErr: forge.ErrNetwork}, upload("a.png"), ErrForge},
		{"AF-8_push_failure", fakeRuns{}, &fakeForge{head: runBranch, putErr: forge.ErrAuth}, upload("a.png"), forge.ErrAuth},
		{"AF-8_answer_without_every_url", fakeRuns{}, &fakeForge{head: runBranch}, upload("a.png"), ErrForge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newService(t, tc.runs, tc.f).Push(ctx, "r1", testToken, tc.in)
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
	t.Run("AF-7_unknown_project", func(t *testing.T) {
		svc, err := New(Deps{Runs: fakeRuns{}, Config: config.Config{}, Forge: &fakeForge{}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Push(ctx, "r1", testToken, upload("a.png")); !errors.Is(err, ErrNotOwn) {
			t.Errorf("err = %v, want ErrNotOwn", err)
		}
	})
	t.Run("AF-8_push_failure_names_the_cause", func(t *testing.T) {
		f := &fakeForge{head: runBranch, putErr: errors.New("HTTP 422 Reference update failed")}
		_, err := newService(t, fakeRuns{}, f).Push(ctx, "r1", testToken, upload("a.png"))
		if !errors.Is(err, ErrForge) || !strings.Contains(err.Error(), "Reference update failed") {
			t.Errorf("err = %v, want ErrForge with the cause", err)
		}
	})
}

func TestNewNeedsDeps(t *testing.T) {
	if _, err := New(Deps{}); !errors.Is(err, ErrDeps) {
		t.Errorf("New = %v, want ErrDeps", err)
	}
}

// TestBranch covers SCENARIOS AF-6: the assets branch name.
func TestBranch(t *testing.T) {
	cases := []struct{ in, want string }{
		{"feat/948-fanind-hosts", "assets/pr-7-948-fanind-hosts"},
		{"fix/--Weird__Name!!", "assets/pr-7-weird-name"},
		{"", "assets/pr-7-images"},
		{"feat/" + strings.Repeat("a", 59) + "-bbbb", "assets/pr-7-" + strings.Repeat("a", 59)},
	}
	for _, tc := range cases {
		t.Run("AF-6_"+tc.want, func(t *testing.T) {
			if got := Branch(7, tc.in); got != tc.want {
				t.Errorf("Branch(7, %q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
