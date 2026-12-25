package sched

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// The branch and the verify step the handover tests use.
const (
	branchA1   = "feat/a1"
	verifyTest = "verify: test"
)

// fakeBranchWork records each save and answers the branch log it was given.
type fakeBranchWork struct {
	rt      *fakeRuntime
	mu      sync.Mutex
	saved   string
	saveErr error
	log     BranchLog
	logErr  error
	saves   []savedWork
	during  func() // runs inside Save, before it answers
	// changed and changedErr answer Changed; pushed and salvageErr answer Salvage, which records salvages.
	changed    []string
	changedErr error
	pushed     bool
	salvageErr error
	salvages   []savedWork
	// recorded is posted once Salvage recorded its call, which a held one never shows the loop.
	recorded signal
	// begin, when set, keeps Salvage from recording its call until it is closed; hold keeps it from answering.
	begin, hold chan struct{}
	// atSalvage, when set, runs inside Salvage once its call is recorded.
	atSalvage func(ctx context.Context, branch string)
	// tip is the head PushUnpushed answers as pushed, once; onPush runs inside it, pushErr fails it and keeps tip.
	tip      string
	onPush   func()
	pushErr  error
	unpushed []savedWork
	// remote and remoteErr answer RemoteHead.
	remote    string
	remoteErr error
}

func (f *fakeBranchWork) PushUnpushed(_ context.Context, tree, branch string) (string, bool, error) {
	offLoop("BranchWork.PushUnpushed")
	if f.onPush != nil {
		f.onPush()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unpushed = append(f.unpushed, savedWork{tree: tree, branch: branch})
	if f.pushErr != nil {
		return f.tip, false, f.pushErr
	}
	head := f.tip
	f.tip = ""
	return head, head != "", nil
}

func (f *fakeBranchWork) RemoteHead(context.Context, string, string) (string, error) {
	offLoop("BranchWork.RemoteHead")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.remote, f.remoteErr
}

// pushScans lists the PushUnpushed calls so far.
func (f *fakeBranchWork) pushScans() []savedWork {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.unpushed)
}

func (f *fakeBranchWork) Changed(context.Context, config.Project, string) ([]string, error) {
	offLoop("BranchWork.Changed")
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.changed), f.changedErr
}

func (f *fakeBranchWork) Salvage(ctx context.Context, _ config.Project, tree, branch, message string) (bool, error) {
	offLoop("BranchWork.Salvage")
	stopped := f.rt.stops()
	f.mu.Lock()
	begin := f.begin
	f.mu.Unlock()
	if begin != nil {
		<-begin
	}
	f.mu.Lock()
	f.salvages = append(f.salvages, savedWork{tree: tree, branch: branch, message: message, stopped: stopped})
	hold, at := f.hold, f.atSalvage
	f.mu.Unlock()
	f.recorded.post()
	if at != nil {
		at(ctx, branch)
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pushed, f.salvageErr
}

// holdSalvage holds Salvage before it records its call until begin, then before it answers until release.
func (f *fakeBranchWork) holdSalvage() (begin, release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pushed, f.begin, f.hold = true, make(chan struct{}), make(chan struct{})
	first, hold := f.begin, f.hold
	return sync.OnceFunc(func() { close(first) }), func() { close(hold) }
}

// salvaged lists the Salvage calls so far.
func (f *fakeBranchWork) salvaged() []savedWork {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.salvages)
}

// savedWork is one Save call and the workers stopped when it came.
type savedWork struct {
	tree, branch, message string
	stopped               []string
}

func (f *fakeBranchWork) Save(_ context.Context, _ config.Project, tree, branch, message string) (string, error) {
	offLoop("BranchWork.Save")
	stopped := f.rt.stops()
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves = append(f.saves, savedWork{tree: tree, branch: branch, message: message, stopped: stopped})
	return f.saved, f.saveErr
}

func (f *fakeBranchWork) Log(context.Context, config.Project, string) (BranchLog, error) {
	offLoop("BranchWork.Log")
	return f.log, f.logErr
}

func (f *fakeBranchWork) calls() []savedWork {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.saves)
}

// fakePRViews answers one PR view.
type fakePRViews struct {
	pr  forge.PR
	err error
}

func (f *fakePRViews) PRView(context.Context, config.Project, int) (forge.PR, error) {
	offLoop("PRViews.PRView")
	return f.pr, f.err
}

// handoverTriggers spend run's budget in each way a handover starts; reason starts the run's end detail.
var handoverTriggers = []struct {
	name   string
	reason string
	spend  func(h *harness, run model.Run)
}{
	{"tokens", "token budget spent: 3000000 of 3000000 billable-weighted tokens (budgets.max_tokens_per_run)", func(h *harness, run model.Run) {
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
	}},
	{"context", "context 80% full, roll-over at 75%", func(h *harness, run model.Run) {
		h.spend(run.ID, model.Budget{ContextPct: 80, Compactions: CompactionsPerRun})
	}},
	{"fix_rounds", "fix budget spent: fix round 3 of 2", func(h *harness, run model.Run) {
		h.spend(run.ID, model.Budget{FixRounds: 3})
	}},
	{"stall", "no progress for 10m0s after the stall nudge", func(h *harness, run model.Run) {
		h.send(run.Worker.Agent, quietStall(""))
		h.nudged(run.Worker.Agent, 1)
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.send(run.Worker.Agent, quietStall("still hangs"))
	}},
	{"wall", "wall time spent", func(h *harness, run model.Run) {
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		for h.clk.Now().Before(epoch.Add(workerMaxWall)) {
			h.advance(workerTimeout)
		}
	}},
}

// factsHarness is a harness whose task a1 has PR #7 with a red check and a red review, a branch with one commit
// and uncommitted work, and a verify run that failed at step test.
func factsHarness(t *testing.T) (*harness, *fakeBranchWork) {
	t.Helper()
	h := newHarness(t, testConfig())
	bw := &fakeBranchWork{rt: h.rt, saved: wipHash,
		log: BranchLog{Commits: []string{commitParse}, Stat: " parse.go | 3 ++-"}}
	h.branches = bw
	h.prs = &fakePRViews{pr: forge.PR{Number: 7, State: forge.StateOpen, HeadSHA: "abc1234deadbeef",
		Checks: []forge.Check{{Name: "ci", State: forge.CheckFailure},
			{Name: gate.ReviewContext, State: forge.CheckFailure}}}}
	h.reviewText = &fakeReviewText{text: "Blockers\n- parse.go:3 drops the error"}
	return h, bw
}

func TestHandoverFacts(t *testing.T) {
	parallel(t)
	for _, tc := range handoverTriggers {
		t.Run("AW-35_AW-36_"+tc.name+"_handover_saves_the_work_and_lists_the_branch_facts", func(t *testing.T) {
			h, bw := factsHarness(t)
			h.start()
			task := ownerTask("a1")
			task.PR = 7
			h.addTask(task)
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			run := h.run(RunID("a1", 1))
			h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, branchA1) })
			for _, d := range []string{"verify: lint", verifyTest, verifyFail} {
				h.tx(func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha,
						TaskID: "a1", RunID: run.ID, Detail: d})
					return err
				})
			}
			tc.spend(h, run)
			h.until(h.runIn(RunID("a1", 2), model.RunWorking))
			tree := h.treeOf(run.Hint)
			saves := bw.calls()
			if len(saves) != 1 {
				t.Fatalf("saves = %+v, want one", saves)
			}
			if s := saves[0]; s.tree != tree || s.branch != branchA1 || !slices.Contains(s.stopped, run.Worker.Agent) ||
				!strings.Contains(s.message, "run 1") {
				t.Errorf("save = %+v, want %s on feat/a1 after %s stopped, naming run 1", s, tree,
					run.Worker.Agent)
			}
			got := h.startSpec(AgentName("a1", 2)).Prompt
			for _, want := range []string{
				"Run 1 of this task ended: " + tc.reason,
				"- " + savedNote(wipHash, branchA1),
				"### Commits\n\n- abc1234 parse the header\n\n```text\n parse.go | 3 ++-\n```",
				"### Pull request\n\n- PR #7: OPEN, head abc1234\n- ci: failure\n- " + gate.ReviewContext + ": failure",
				"### Review findings\n\n```text\nBlockers\n- parse.go:3 drops the error\n```",
				"### Last failing step\n\nverify step `test`: fail",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("next prompt lacks %q:\n%s", want, got)
				}
			}
		})
	}

	t.Run("AW-36_a_clean_tree_saves_nothing_and_says_nothing", func(t *testing.T) {
		h, bw := factsHarness(t)
		bw.saved = ""
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.startSpec(AgentName("a1", 2)).Prompt; strings.Contains(got, "fanind committed") {
			t.Errorf("next prompt names a save of a clean tree:\n%s", got)
		}
	})

	t.Run("AW-36_an_unsaved_tree_still_hands_over_and_says_where_the_work_is", func(t *testing.T) {
		h, bw := factsHarness(t)
		bw.saveErr = errors.New("git push: rejected")
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		got := h.startSpec(AgentName("a1", 2)).Prompt
		if !strings.Contains(got, "fanind could not save the work") || !strings.Contains(got, "git push: rejected") {
			t.Errorf("next prompt lacks the failed save:\n%s", got)
		}
		h.until(h.logged("cannot save the spent run's work"))
	})

	t.Run("AW-35_unreadable_facts_are_named_never_guessed", func(t *testing.T) {
		h, bw := factsHarness(t)
		bw.logErr = errors.New("git log: bad revision")
		h.prs = &fakePRViews{err: forge.ErrNetwork}
		h.start()
		task := ownerTask("a1")
		task.PR = 7
		h.addTask(task)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.spend(RunID("a1", 1), model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		got := h.startSpec(AgentName("a1", 2)).Prompt
		for _, want := range []string{"### Commits\n\n- Unreadable: ", "bad revision",
			"### Pull request\n\n- Unreadable: ", "### Review findings\n\n" + prompt.NoReview} {
			if !strings.Contains(got, want) {
				t.Errorf("next prompt lacks %q:\n%s", want, got)
			}
		}
	})

	t.Run("AW-35_a_passed_verify_clears_the_failing_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		for _, d := range []string{verifyTest, verifyFail, verifyTest, "verify: pass"} {
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha,
					TaskID: "a1", RunID: run.ID, Detail: d})
				return err
			})
		}
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(got,
			"### Last failing step\n\n"+prompt.NoFailedStep) {
			t.Errorf("next prompt lists a step that passed since:\n%s", got)
		}
	})

	t.Run("AW-35_a_task_canceled_during_the_save_starts_no_run", func(t *testing.T) {
		h, bw := factsHarness(t)
		var cancelErr error
		bw.during = func() {
			svc := owner.New(h.st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
			cancelErr = svc.Cancel(h.t.Context(), "a1", "", cancelReason)
		}
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(func() bool { return len(bw.calls()) == 1 })
		h.noBackground()
		if cancelErr != nil {
			t.Fatalf("cancel during the save: %v", cancelErr)
		}
		for _, s := range h.rt.starts() {
			if s.Agent == AgentName("a1", 2) {
				t.Errorf("run 2 started after its task was canceled")
			}
		}
	})
}

func TestCompaction(t *testing.T) {
	parallel(t)
	t.Run("AW-37_a_full_context_compacts_the_claude_session_instead_of_a_fresh_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContextPct: 80})
		if got := h.nudged(run.Worker.Agent, 1); !cmp.Equal(got, []string{CompactCommand}) {
			t.Fatalf("prompts = %q, want the compact command", got)
		}
		h.spend(run.ID, model.Budget{ContextPct: 85, Compactions: 1, Compacting: true})
		h.quiet()
		if got := h.rt.sent(run.Worker.Agent); len(got) != 1 {
			t.Errorf("prompts while compacting = %q, want the one compact command", got)
		}
		if got := len(h.runs("a1")); got != 1 {
			t.Errorf("runs = %d, want the same session to continue", got)
		}
		h.spend(run.ID, model.Budget{ContextPct: 20, Compactions: 1, Compacting: true})
		h.until(func() bool { return !h.run(run.ID).Budget.Compacting })
		if got := h.events("a1", model.EventWorkerNudged); !slices.Contains(got, CompactDetail) {
			t.Errorf("nudge events = %q, want %q", got, CompactDetail)
		}
	})

	t.Run("AW-37_after_compactions_per_run_a_full_context_hands_over", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContextPct: 80, Compactions: CompactionsPerRun})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no compaction past the limit", got)
		}
	})

	t.Run("AW-37_an_opencode_run_hands_over_at_once", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].WorkerKind = kindOC
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContextPct: 80})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no compaction for opencode", got)
		}
	})

	t.Run("AW-37_an_undeliverable_compaction_fails_the_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.promptErr = errors.New("herdr: pane gone")
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContextPct: 80})
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.run(run.ID).State; got != model.RunFailed {
			t.Errorf("run = %s, want failed", got)
		}
	})
}

func TestBillableBudget(t *testing.T) {
	parallel(t)
	t.Run("AW-38_cached_input_alone_does_not_spend_the_token_budget", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{TotalTokens: 30_000_000, BillableTokens: 2_999_999})
		h.quiet()
		if got := len(h.runs("a1")); got != 1 {
			t.Errorf("runs = %d, want no handover below the billable limit", got)
		}
	})
}

// see SCENARIOS SP-43
func TestHandoverLaunchRead(t *testing.T) {
	parallel(t)
	t.Run("SP-43_an_unreadable_runs_read_delays_the_launch_and_fails_nothing", func(t *testing.T) {
		parallel(t)
		h := newHarness(t, wallConfig())
		var failed atomic.Bool
		h.storeOpts = append(h.storeOpts, store.WithReadHook(func(string) error {
			if strings.Contains(string(debug.Stack()), ").launchHandedOver(") && failed.CompareAndSwap(false, true) {
				return errStoreFault
			}
			return nil
		}))
		h.reopen()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.clk.Advance(wallMax)
		h.until(failed.Load)
		h.onLoop(func(context.Context) {}) // the failed step ended, so its retry is armed
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Fatalf("task = %s after the failed read, want running", got)
		}
		h.advance(RetryAfter)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
	})
}
