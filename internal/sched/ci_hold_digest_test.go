package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// fakeBaseLog answers a failed-log read of a commit with log or err and records the SHAs it was asked for.
type fakeBaseLog struct {
	mu   sync.Mutex
	log  string
	err  error
	asks []string
}

func (f *fakeBaseLog) FailedLog(context.Context, config.Project, int) (string, error) {
	offLoop("BaseLog.FailedLog")
	return "", errors.New("no pr log in this fake")
}

func (f *fakeBaseLog) FailedLogOn(_ context.Context, _ config.Project, sha string) (string, error) {
	offLoop("BaseLog.FailedLogOn")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, sha)
	return f.log, f.err
}

func timeoutLog(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "digest", "testdata", "timeout.log"))
	if err != nil {
		t.Fatalf("read the timeout fixture: %v", err)
	}
	return string(b)
}

// see SCENARIOS GH-38
func TestCIHoldDigest(t *testing.T) {
	parallel(t)
	holdFix := func(t *testing.T, fl *fakeBaseLog) model.Task {
		t.Helper()
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.failLog = fl
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldCI || hs[0].FixTask == "" {
			t.Fatalf("holds = %+v, want one ci hold with a fix task", hs)
		}
		return r.task(hs[0].FixTask)
	}

	t.Run("GH-38_the_ci_fix_task_gets_the_digest_with_the_hung_test", func(t *testing.T) {
		fl := &fakeBaseLog{log: timeoutLog(t)}
		fix := holdFix(t, fl)
		const hung = "github.com/polandy/fanin/internal/sched.TestHungQueue"
		if !strings.HasPrefix(fix.Title, CIFixTitle+baseMain+": "+checkBuild) || !strings.Contains(fix.Title, hung) {
			t.Errorf("title = %q, want the ci fix prefix, the check and %s", fix.Title, hung)
		}
		if !strings.Contains(fix.Prompt, hung) || !strings.Contains(fix.Prompt, digest.SuspectTimeoutHint) ||
			!strings.Contains(fix.Prompt, CIFixGuide) {
			t.Errorf("prompt = %q, want the hung test, the timeout hint and the fix guide", fix.Prompt)
		}
		if len(fl.asks) != 1 || fl.asks[0] != redSHA {
			t.Errorf("log reads = %v, want one of the red base head %s", fl.asks, redSHA)
		}
	})

	t.Run("GH-38_an_unreadable_log_still_creates_the_task_and_says_so", func(t *testing.T) {
		fix := holdFix(t, &fakeBaseLog{err: errors.New("gh down")})
		if fix.Title != CIFixTitle+baseMain+": "+checkBuild {
			t.Errorf("title = %q, want the plain ci fix title", fix.Title)
		}
		if !strings.Contains(fix.Prompt, "unreadable") || !strings.Contains(fix.Prompt, "gh down") {
			t.Errorf("prompt = %q, want it to say the log could not be read", fix.Prompt)
		}
	})
}

// see SCENARIOS GH-38
func TestSuspectFixDigest(t *testing.T) {
	r := prRig(t, mergeConfig(), redPR())
	r.start()
	a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
	d := digest.Parse(timeoutLog(t))
	for _, run := range []model.Run{a1, a2} {
		if _, err := r.s.recordFailingTests(t.Context(), r.cfg.Projects[0], run, d); err != nil {
			t.Fatal(err)
		}
	}
	fixes := r.fixTasks()
	if len(fixes) == 0 || !strings.Contains(fixes[0].Prompt, "running tests:") ||
		!strings.Contains(fixes[0].Prompt, "TestHungStore/sub (9m58s)") {
		t.Errorf("fix tasks = %+v, want a prompt with the rendered digest", fixes)
	}
}

// see SCENARIOS UI-30
func TestCIFixOrigin(t *testing.T) {
	parallel(t)
	origin := func(t *testing.T, title string) (model.Task, []string) {
		t.Helper()
		r := newMergeRig(t, mergeConfig())
		head := redBase()
		head.Title = title
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{head}}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 || hs[0].FixTask == "" {
			t.Fatalf("holds = %+v, want one ci hold with a fix task", hs)
		}
		return r.task(hs[0].FixTask), r.events(hs[0].FixTask, model.EventFixOrigin)
	}
	t.Run("UI-30_the_fix_task_records_the_merged_pr_that_went_red", func(t *testing.T) {
		_, evs := origin(t, "feat(x): add y (#41)")
		if len(evs) != 1 || evs[0] != "fixes red "+baseMain+" after #41" {
			t.Errorf("fix_origin details = %q, want one naming #41", evs)
		}
	})
	t.Run("UI-30_a_head_without_a_pr_number_records_the_commit_only", func(t *testing.T) {
		_, evs := origin(t, "chore: direct push")
		if len(evs) != 1 || !strings.Contains(evs[0], redSHA) || strings.Contains(evs[0], "#") {
			t.Errorf("fix_origin details = %q, want one naming the commit and no PR", evs)
		}
	})
}
