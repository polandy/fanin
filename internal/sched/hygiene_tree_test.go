package sched

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	mergeSHA   = "abc\n"
	wtWord     = "worktree"
	headCaller = "head"
)

const (
	useTree   = "/r/alpha-a1"
	remoteOf  = "origin/" + headBranch
	remoteMin = "origin/" + baseMain
)

// gitHygiene is the real hygiene.Tidy on scripted git calls.
type gitHygiene struct{ git *testutil.RecordingRunner }

func (g gitHygiene) SetTitle(context.Context, string, int, string) error { return nil }

func (g gitHygiene) Tidy(ctx context.Context, p config.Project, _ model.Task, head forge.PR) (hygiene.Report, error) {
	offLoop("Hygiene.Tidy")
	return hygiene.Tidy{Titles: g, Runner: g.git}.Run(ctx, hygiene.Request{Project: p, Repo: repoAlpha, Head: head})
}

func (g gitHygiene) on(rep testutil.Reply, args ...string) {
	g.git.Expect(append([]string{gitBin, "-C", useTree}, args...), rep)
}

// read scripts the reads before any merge: the worktree, the fetch and by how many commits the branch is behind.
func (g gitHygiene) read(behind string) {
	g.git.Expect([]string{gitBin, "-C", pathAlpha, wtWord, "list", "--porcelain"},
		testutil.Reply{Stdout: "worktree " + useTree + "\nbranch refs/heads/" + headBranch + "\n"})
	g.on(testutil.Reply{}, "fetch", "origin", baseMain, headBranch)
	g.on(testutil.Reply{Stdout: behind + "\n"}, "rev-list", "--count", remoteOf+".."+remoteMin)
}

func (g gitHygiene) status(rep testutil.Reply) {
	g.on(rep, "--no-optional-locks", "status", "--porcelain", "--untracked-files=no")
}

func (g gitHygiene) mergeHead(rep testutil.Reply) {
	g.on(rep, "rev-parse", "-q", "--verify", "MERGE_HEAD")
}

// dirty scripts a tree with a merge the worker resolved and staged.
func (g gitHygiene) dirty() {
	g.read("1")
	g.status(testutil.Reply{Stdout: "M  a.go\nM  docs/b.md\n"})
	g.mergeHead(testutil.Reply{Stdout: mergeSHA})
}

// merges scripts a clean tree whose base is merged and pushed.
func (g gitHygiene) merges() {
	g.read("1")
	g.status(testutil.Reply{})
	g.mergeHead(testutil.Reply{ExitCode: 1})
	g.on(testutil.Reply{Stdout: "orig\n"}, "rev-parse", "HEAD")
	g.on(testutil.Reply{}, "merge", "--no-edit", remoteOf)
	g.on(testutil.Reply{Stdout: "orig\n"}, "rev-parse", "HEAD")
	g.on(testutil.Reply{}, "merge", "--no-edit", remoteMin)
	g.git.Expect(mergecheck.Argv(useTree, mergecheck.All, "HEAD"), testutil.Reply{})
	g.on(testutil.Reply{Stdout: "merged\n"}, "rev-parse", "HEAD")
	g.on(testutil.Reply{}, "push", "origin", "HEAD:refs/heads/"+headBranch)
}

// treeCaller is one of the two callers of Tidy, up to the read of the tree the case is about.
type treeCaller struct {
	name  string
	timer string
	// rig returns a rig that reaches the caller, with the git calls before its Tidy scripted.
	rig func(t *testing.T, g gitHygiene) *mergeRig
	// after scripts the git calls the task makes once its base is merged.
	after func(g gitHygiene)
}

func treeConfig() config.Config {
	c := mergeConfig()
	c.Projects[0].Gate.NetworkOutage = config.Duration(2 * time.Hour)
	return c
}

func treeCallers() []treeCaller {
	return []treeCaller{
		{headCaller, TimerHeadRetry, func(t *testing.T, _ gitHygiene) *mergeRig {
			return prRig(t, treeConfig(), greenPR())
		}, func(gitHygiene) {}},
		{"catch_up", gate.TimerRetry, func(t *testing.T, g gitHygiene) *mergeRig {
			g.read("0")
			r, _ := reviewRig(t, treeConfig(), noReviewPR(headFirst), greenAt(headFirst))
			return r
		}, func(g gitHygiene) { g.read("0") }},
	}
}

// see SCENARIOS PH-21 to PH-24
func TestPRHygieneTreeInUse(t *testing.T) {
	for _, c := range treeCallers() {
		start := func(t *testing.T, g gitHygiene, script func()) (*mergeRig, model.Run) {
			r := c.rig(t, g)
			r.hygiene = g
			r.withOwner()
			script()
			r.start()
			return r, r.startPR("a1", "")
		}
		// nextTry waits for the caller's timer due after now and moves the clock to it.
		nextTry := func(r *mergeRig) {
			r.t.Helper()
			r.until(func() bool { return r.timers("a1")[c.timer].After(r.clk.Now()) })
			r.noBackground()
			r.advance(r.timers("a1")[c.timer].Sub(r.clk.Now()))
		}

		t.Run("PH-21_"+c.name+"_a_working_worker_defers_hygiene_until_it_stops", func(t *testing.T) {
			g := gitHygiene{testutil.NewRecordingRunner(t)}
			r, run := start(t, g, g.dirty)
			r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
			r.report(run, donePR)
			nextTry(r)
			r.until(func() bool { return r.timers("a1")[c.timer].After(r.clk.Now()) })
			r.noBackground()
			g.git.Done() // the second look saw the worker still at work and called no git
			if n := r.questionsOf("a1"); n != 0 {
				t.Fatalf("open questions = %d, want none while the worker works", n)
			}
			before := len(g.git.Calls())
			g.merges()
			c.after(g)
			r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle})
			nextTry(r)
			r.until(r.taskIn("a1", model.TaskDone))
			g.git.Done()
			var merges []string
			for _, cmd := range g.git.Calls()[before:] {
				if slices.Contains(cmd.Argv, "merge") || slices.Contains(cmd.Argv, "push") {
					merges = append(merges, strings.Join(cmd.Argv[3:], " "))
				}
			}
			want := []string{"merge --no-edit " + remoteOf, "merge --no-edit " + remoteMin,
				"push origin HEAD:refs/heads/" + headBranch}
			if diff := cmp.Diff(want, merges); diff != "" {
				t.Errorf("merge and push after the worker stopped (-want +got):\n%s", diff)
			}
		})

		t.Run("PH-22_"+c.name+"_a_dirty_tree_nobody_works_in_asks_once_naming_the_files", func(t *testing.T) {
			g := gitHygiene{testutil.NewRecordingRunner(t)}
			r, run := start(t, g, g.dirty)
			r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
			r.report(run, donePR)
			r.until(func() bool { return r.timers("a1")[c.timer].After(r.clk.Now()) })
			r.noBackground()
			g.dirty()
			r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle})
			nextTry(r)
			q := r.stuckQuestion("a1")
			r.noBackground()
			g.git.Done()
			for _, want := range []string{HygieneFailedDetail + "#42: ", owner.DirtyTreeMarker, useTree, fileA, "docs/b.md",
				"merge in progress"} {
				if !strings.Contains(q.Question, want) {
					t.Errorf("question = %q, want it to name %q", q.Question, want)
				}
			}
			if got := q.Options[q.Recommended].Label; got != owner.StuckRetryGate {
				t.Errorf("recommended %q, want %q", got, owner.StuckRetryGate)
			}
			if got := labels(q); got[0] != owner.StuckRetryGate || got[len(got)-1] != owner.StuckCancel {
				t.Errorf("options = %q, want retry gate first and cancel last", got)
			}
			if n := r.questionsOf("a1"); n != 1 {
				t.Errorf("open questions = %d, want exactly one", n)
			}
			if _, ok := r.timers("a1")[c.timer]; ok {
				t.Errorf("%s armed, want none beside the question", c.timer)
			}
		})

		t.Run("PH-24_"+c.name+"_an_unreadable_status_is_read_again_without_a_question", func(t *testing.T) {
			g := gitHygiene{testutil.NewRecordingRunner(t)}
			r, run := start(t, g, func() {
				g.read("1")
				g.status(testutil.Reply{ExitCode: 128, Stderr: "index file corrupt"})
				g.merges()
				c.after(g)
			})
			r.report(run, donePR)
			r.until(func() bool { return r.timers("a1")[c.timer].After(r.clk.Now()) })
			if n := r.questionsOf("a1"); n != 0 {
				t.Errorf("open questions = %d, want none", n)
			}
			nextTry(r)
			r.until(r.taskIn("a1", model.TaskDone))
			g.git.Done()
		})

		t.Run("PH-2_"+c.name+"_a_clean_tree_is_merged_while_the_worker_works", func(t *testing.T) {
			g := gitHygiene{testutil.NewRecordingRunner(t)}
			r, run := start(t, g, func() {
				g.merges()
				c.after(g)
			})
			r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
			r.report(run, donePR)
			r.until(r.taskIn("a1", model.TaskDone))
			g.git.Done()
		})
	}
}

// see SCENARIOS PH-24
func TestPRHygieneStatusOutageEnds(t *testing.T) {
	cfg := treeConfig()
	cfg.Projects[0].Gate.NetworkOutage = config.Duration(gate.RetryInterval)
	r := prRig(t, cfg, greenPR())
	r.hygiene = &fakeHygiene{err: hygiene.ErrStatus}
	r.withOwner()
	r.start()
	run := r.startPR("a1", "")
	r.report(run, donePR)
	r.nextHeadRetry()
	q := r.stuckQuestion("a1")
	if got := q.Options[q.Recommended].Label; got != owner.StuckRetryGate {
		t.Errorf("recommended %q, want %q", got, owner.StuckRetryGate)
	}
	if !strings.Contains(q.Question, "2 reads") {
		t.Errorf("question = %q, want it to say how often the tree was read", q.Question)
	}
}

// see SCENARIOS PH-21
func TestWorkerWorking(t *testing.T) {
	now := epoch
	for _, tc := range []struct {
		name string
		w    *watch
		want bool
	}{
		{"PH-21_no_watch", nil, false},
		{"PH-21_not_observed_yet", &watch{}, true},
		{"PH-21_status_unknown", &watch{seen: true, unknown: true, last: runtime.RunEvent{Type: runtime.RunEventUnreachable}}, true},
		{"PH-21_working", &watch{seen: true, last: runtime.RunEvent{Type: runtime.RunEventWorking}}, true},
		{"PH-21_answered_in_its_pane", &watch{seen: true, last: runtime.RunEvent{Type: runtime.RunEventAnsweredInPane}}, true},
		{"PH-21_held_by_its_background_work", &watch{seen: true, bgSince: now,
			last: runtime.RunEvent{Type: runtime.RunEventBackground}}, true},
		{"PH-21_background_work_past_its_limit", &watch{seen: true, bgSince: now.Add(-BGFooterMax),
			last: runtime.RunEvent{Type: runtime.RunEventBackground}}, false},
		{"PH-21_idle_in_its_pane", &watch{seen: true, last: runtime.RunEvent{Type: runtime.RunEventIdle}}, false},
		{"PH-21_quiet", &watch{seen: true, last: runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallQuiet}}, false},
		{"PH-21_in_a_dialog", &watch{seen: true, last: runtime.RunEvent{Type: runtime.RunEventDialog}}, false},
		{"PH-21_gone", &watch{seen: true, last: runtime.RunEvent{Type: runtime.RunEventGone}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.w.worksInTree(now); got != tc.want {
				t.Errorf("working = %t, want %t", got, tc.want)
			}
		})
	}
}
