package sched

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/gitea"
	"github.com/polandy/fanin/internal/model"
)

const (
	keySHA     = "sha"
	giteaOpen  = "open"
	apiPulls   = "/api/v1/repos/" + repoAlpha + "/pulls"
	apiCompare = "/api/v1/repos/" + repoAlpha + "/compare/main...feat/alpha-42"
)

// giteaOpener drives a real Gitea client against a fake server; it implements BranchOpener for project alpha.
type giteaOpener struct {
	client *gitea.Client
	mu     sync.Mutex
	calls  []string
	posted []map[string]any
}

// newGiteaOpener serves the Gitea API with the open PRs list (status listStatus), the branch's commits (newest
// first) and a created PR number 42.
func newGiteaOpener(t *testing.T, listStatus int, open []map[string]any, commits []string) *giteaOpener {
	t.Helper()
	g := &giteaOpener{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		key := req.Method + " " + req.URL.Path
		g.mu.Lock()
		g.calls = append(g.calls, key)
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch key {
		case "GET " + apiPulls:
			w.WriteHeader(listStatus)
			if listStatus == http.StatusOK {
				_ = json.NewEncoder(w).Encode(open)
			}
		case "GET " + apiCompare:
			var cs []map[string]any
			for i, m := range commits {
				cs = append(cs, map[string]any{keySHA: "c" + string(rune('0'+i)), "commit": map[string]any{"message": m}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_commits": len(cs), "commits": cs})
		case "POST " + apiPulls:
			b, _ := io.ReadAll(req.Body)
			var doc map[string]any
			_ = json.Unmarshal(b, &doc)
			g.mu.Lock()
			g.posted = append(g.posted, doc)
			g.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(giteaPR(prNumber, headBranch))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := gitea.New(srv.Client(), srv.URL, forge.NewSecret("token"), nil)
	if err != nil {
		t.Fatal(err)
	}
	g.client = c
	return g
}

func giteaPR(number int, head string) map[string]any {
	return map[string]any{"number": number, "title": prTitle, "state": giteaOpen, "mergeable": true,
		"head": map[string]any{"ref": head, keySHA: greenPR().HeadSHA}, "base": map[string]any{"ref": baseMain, keySHA: "000"}}
}

func (g *giteaOpener) OpenBranch(ctx context.Context, p config.Project, branch string) (int, bool, error) {
	offLoop("Opener.OpenBranch")
	return g.client.OpenBranch(ctx, repoAlpha, p.Base, branch)
}

func (g *giteaOpener) posts() []map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.posted)
}

// giteaPushRig is a PR task rig whose project is on the Gitea forge; the gate reads a green docs PR 42.
func giteaPushRig(t *testing.T, g *giteaOpener) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Forge = "gt"
	r := prRig(t, cfg)
	r.f.files = []string{docFile}
	r.gates = &fakeGates{forge: r.f, kind: forge.KindGitea}
	r.opener = g
	r.withOwner()
	return r
}

func TestOpenPushed(t *testing.T) {
	pushed := model.Result{Kind: model.ResultPushed, Branch: headBranch}

	t.Run("GT-1_a_pushed_branch_gets_its_PR_titled_by_the_oldest_commit_and_the_gate_starts", func(t *testing.T) {
		g := newGiteaOpener(t, http.StatusOK, nil, []string{"fix: second\n", "feat: first\n"})
		r := giteaPushRig(t, g)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, pushed)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		posts := g.posts()
		if len(posts) != 1 {
			t.Fatalf("PRs opened = %d, want 1", len(posts))
		}
		want := map[string]any{"head": headBranch, "base": baseMain, "title": "feat: first",
			"body": "- feat: first\n- fix: second\n\n" + gitea.Footer}
		if diff := cmp.Diff(want, posts[0]); diff != "" {
			t.Errorf("open body (-want +got):\n%s", diff)
		}
		if !strings.HasSuffix(posts[0]["body"].(string), "Opened by fanin.") {
			t.Errorf("body = %q, want the fanin footer", posts[0]["body"])
		}
		if v := r.events("a1", model.EventGateVerdict); len(v) != 1 {
			t.Errorf("verdicts = %q, want the gate to have run once", v)
		}
		if got := r.events("a1", model.EventWorkerNudged); len(got) != 0 {
			t.Errorf("nudges = %q, want none: a Gitea worker never opens its own PR", got)
		}
	})

	t.Run("GT-1_an_open_PR_for_the_branch_is_reused", func(t *testing.T) {
		g := newGiteaOpener(t, http.StatusOK, []map[string]any{giteaPR(prNumber, headBranch)}, nil)
		r := giteaPushRig(t, g)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, pushed)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		if posts := g.posts(); len(posts) != 0 {
			t.Errorf("PRs opened = %d, want the open one reused", len(posts))
		}
	})

	t.Run("GT-1_a_list_failure_opens_no_PR_and_asks_the_owner_with_a_retryable_cause", func(t *testing.T) {
		g := newGiteaOpener(t, http.StatusInternalServerError, nil, []string{"feat: first\n"})
		r := giteaPushRig(t, g)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, pushed)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if posts := g.posts(); len(posts) != 0 {
			t.Errorf("PRs opened = %d, want none when the open PRs cannot be listed", len(posts))
		}
		if got := r.lastDetail("a1"); !strings.Contains(got, OpenBranchDetail+headBranch) {
			t.Errorf("task detail = %q, want the open-PR failure", got)
		}
		if q := r.stuckQuestion("a1"); !(q.Cause == model.StopTransient) {
			t.Errorf("question = %+v, want a retryable cause", q)
		}
		if n := len(r.rt.sent(run.Worker.Agent)); n != 0 {
			t.Errorf("prompts = %d, want none: the worker is never nudged", n)
		}
	})
}
