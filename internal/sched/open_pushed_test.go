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
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/gitea"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	keySHA     = "sha"
	giteaOpen  = "open"
	apiPulls   = "/api/v1/repos/" + repoAlpha + "/pulls"
	apiCompare = "/api/v1/repos/" + repoAlpha + "/compare/main...feat/alpha-42"
	// firstCommit is the message of the pushed branch's first commit.
	firstCommit = "feat: first\n"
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
	parallel(t)
	pushed := model.Result{Kind: model.ResultPushed, Branch: headBranch}

	t.Run("GT-1_a_pushed_branch_gets_its_PR_titled_by_the_oldest_commit_and_the_gate_starts", func(t *testing.T) {
		g := newGiteaOpener(t, http.StatusOK, nil, []string{"fix: second\n", firstCommit})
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
		g := newGiteaOpener(t, http.StatusInternalServerError, nil, []string{firstCommit})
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
		if q := r.stuckQuestion("a1"); q.Cause != model.StopTransient {
			t.Errorf("question = %+v, want a retryable cause", q)
		}
		if n := len(r.rt.sent(run.Worker.Agent)); n != 0 {
			t.Errorf("prompts = %d, want none: the worker is never nudged", n)
		}
	})
}

// see SCENARIOS MG-40, GT-1
func TestPushedPRMerges(t *testing.T) {
	parallel(t)
	pushed := model.Result{Kind: model.ResultPushed, Branch: headBranch}
	rig := func(t *testing.T) *mergeRig {
		t.Helper()
		return giteaPushRig(t, newGiteaOpener(t, http.StatusOK, nil, []string{firstCommit}))
	}
	merged := func(t *testing.T, r *mergeRig) {
		t.Helper()
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if r.logged(stepFailed)() {
			t.Errorf("a step failed, want none:\n%s", r.logs.String())
		}
	}

	t.Run("MG-40_the_PR_fanind_opened_for_a_pushed_branch_merges_after_a_second_gate_read", func(t *testing.T) {
		r := rig(t)
		var gated, atMerge atomic.Int64
		r.m.during = func() { atMerge.Store(int64(r.f.prReads())) }
		r.start()
		run := r.startPR("a1", "")
		held, release := r.f.holdRead(func(forge.PR) bool { return true })
		r.report(run, pushed)
		r.await(held)
		gated.Store(int64(r.f.prReads()))
		release()
		r.until(r.taskIn("a1", model.TaskDone))
		merged(t, r)
		if got := atMerge.Load() - gated.Load(); got != 1 {
			t.Errorf("PR reads between the head check and the merge = %d, want 1: the re-gate", got)
		}
	})

	t.Run("MG-40_a_pushed_PR_whose_checks_were_pending_merges_once_green", func(t *testing.T) {
		r := rig(t)
		r.cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute), NociAfterPolls: 5, MaxPolls: 40}
		r.f.answer(pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, pushed)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.f.answer(greenPR())
		r.armGateTimer("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		merged(t, r)
	})

	t.Run("MG-40_a_restart_resumes_the_merge_of_a_pushed_PR", func(t *testing.T) {
		r := rig(t)
		r.questions = nil
		r.start()
		run := r.startPR("a1", "")
		r.stop()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunResult(ctx, run.ID, pushed); err != nil {
				return err
			}
			if err := tx.SetRunState(ctx, run.ID, model.RunReported, ""); err != nil {
				return err
			}
			if err := tx.SetTaskPR(ctx, "a1", prNumber); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskGating, GatingDetail)
		})
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		merged(t, r)
	})
}

// see SCENARIOS MG-40, MG-42
func TestMergePR(t *testing.T) {
	run := func(id model.RunID, kind model.ResultKind, pr int) model.Run {
		r := model.Run{ID: id, TaskID: "a1"}
		if kind != "" {
			r.Result = &model.Result{Kind: kind, PR: pr}
		}
		return r
	}
	cases := []struct {
		name   string
		taskPR int
		runs   []model.Run
		want   int
	}{
		{"MG-42_the_task_PR_wins_over_a_done_pr", prSecond, []model.Run{run("r1", model.ResultDonePR, prNumber)}, prSecond},
		{"MG-42_a_done_pr_of_the_newest_run_counts_without_a_task_PR", 0, []model.Run{run("r1", model.ResultDonePR, prNumber)}, prNumber},
		{"MG-42_an_older_done_pr_without_a_task_PR_names_none", 0,
			[]model.Run{run("r1", model.ResultDonePR, prNumber), run("r2", model.ResultPushed, 0)}, 0},
		{"MG-40_a_pushed_run_takes_the_task_PR", prNumber, []model.Run{run("r1", model.ResultPushed, 0)}, prNumber},
		{"MG-40_a_blocked_run_after_a_pushed_one_takes_the_task_PR", prNumber,
			[]model.Run{run("r1", model.ResultPushed, 0), run("r2", model.ResultBlocked, 0)}, prNumber},
		{"MG-40_a_run_without_a_result_takes_the_task_PR", prNumber, []model.Run{run("r1", "", 0)}, prNumber},
		{"MG-40_a_blocked_run_alone_names_no_PR", prNumber, []model.Run{run("r1", model.ResultBlocked, 0)}, 0},
		{"MG-40_a_pushed_run_without_a_task_PR_names_none", 0, []model.Run{run("r1", model.ResultPushed, 0)}, 0},
		{"MG-40_a_task_without_a_run_names_none", prNumber, nil, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, pr, ok := mergePR(model.Task{ID: "a1", PR: c.taskPR}, c.runs)
			if pr != c.want || ok != (c.want > 0) {
				t.Fatalf("mergePR = #%d, %t, want #%d", pr, ok, c.want)
			}
			if ok && got.ID != c.runs[len(c.runs)-1].ID {
				t.Errorf("run = %s, want the newest", got.ID)
			}
		})
	}
}
