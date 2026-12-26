package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	repoAlpha  = "acme/alpha"
	prNumber   = 42
	prTitle    = "docs: write up the finding"
	issueNum   = 7
	issueURL   = "https://forge.example/acme/alpha/issues/7"
	question   = "which base do you want?"
	codeFile   = "internal/x/x.go"
	docFile    = "docs/dev/finding.md"
	agentFile  = "CLAUDE.md"
	closeByHnd = "close it by hand"
	headBranch = "feat/alpha-42"
)

var (
	errNoteDown = errors.New("signal down")
	errPaneGone = errors.New("pane gone")
	errNoForge  = errors.New("no forge for alpha")
)

// fakeNotifier records every note, or fails each with err.
type fakeNotifier struct {
	mu    sync.Mutex
	notes []notify.Note
	err   error
	// begin, when set, keeps Notify from recording its note until it is closed.
	begin chan struct{}
}

func (f *fakeNotifier) Notify(_ context.Context, n notify.Note) error {
	offLoop("Notifier.Notify")
	f.mu.Lock()
	begin := f.begin
	f.mu.Unlock()
	if begin != nil {
		<-begin
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, n)
	return f.err
}

func (f *fakeNotifier) sent() []notify.Note {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]notify.Note(nil), f.notes...)
}

// fakeForge answers PR from a queue whose last answer repeats, and Files from fixed values.
type fakeForge struct {
	mu       sync.Mutex
	prs      []forge.PR
	errs     []error
	files    []string
	filesErr error
	// filesFail is how many Files reads fail with filesErr before one succeeds; 0 fails every read.
	filesFail int
	// filesOK is how many Files reads succeed before filesErr fails them.
	filesOK   int
	filesRead int
	patches   []forge.FilePatch
	// changes are the complete file list CompleteFiles answers.
	changes []forge.FileChange
	reads     int
	// calls counts every PR read, queued or by number.
	calls int
	// byNum answers a read of its PR numbers before the queue, so several PR tasks hold distinct PRs.
	byNum map[int]forge.PR
	// contents are the repo files File answers; a missing one is forge.ErrNotFound.
	contents map[string]string
	// scopes are the token scopes TokenScopes answers; the zero value is a token that reports none.
	scopes forge.TokenScopeInfo
	// runs is the workflow run state Runs answers for every head.
	runs forge.RunState
	// behind is how many base commits BaseAhead says every head lacks.
	behind int
	// edits is how often the PR body was edited; every edit changes the body of each answer.
	edits int
	// holdOn, when set, holds the first read whose answer it matches: held is signalled, then hold is awaited.
	holdOn func(forge.PR) bool
	held   chan struct{}
	hold   chan struct{}
}

// holdRead holds the first later read that answers a PR match accepts; the read signals held and returns on release.
func (f *fakeForge) holdRead(match func(forge.PR) bool) (held <-chan struct{}, release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holdOn, f.held, f.hold = match, make(chan struct{}, 1), make(chan struct{})
	return f.held, func() { close(f.hold) }
}

func (f *fakeForge) Runs(context.Context, string, string) (forge.RunState, error) {
	offLoop("Forge.Runs")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs, nil
}

func (f *fakeForge) BaseAhead(context.Context, string, string, string) (forge.BaseDiff, error) {
	offLoop("Forge.BaseAhead")
	f.mu.Lock()
	defer f.mu.Unlock()
	return forge.BaseDiff{Commits: f.behind}, nil
}

func (f *fakeForge) UpdateBranch(context.Context, string, int, string) (string, error) {
	offLoop("Forge.UpdateBranch")
	return "", nil
}

// setRuns answers every later Runs read with st.
func (f *fakeForge) setRuns(st forge.RunState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = st
}

func (f *fakeForge) TokenScopes(context.Context) (forge.TokenScopeInfo, error) {
	offLoop("Forge.TokenScopes")
	return f.scopes, nil
}

func (f *fakeForge) Patches(context.Context, string, int) ([]forge.FilePatch, error) {
	offLoop("Forge.Patches")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.patches, nil
}

func (f *fakeForge) File(_ context.Context, _, _, p string) ([]byte, error) {
	offLoop("Forge.File")
	f.mu.Lock()
	defer f.mu.Unlock()
	body, ok := f.contents[p]
	if !ok {
		return nil, forge.ErrNotFound
	}
	return []byte(body), nil
}

func (f *fakeForge) PR(_ context.Context, _ string, n int) (forge.PR, error) {
	offLoop("Forge.PR")
	pr, err := f.nextPR(n)
	f.mu.Lock()
	pr.Body += editedBody(f.edits)
	match := f.holdOn != nil && f.holdOn(pr)
	held, hold := f.held, f.hold
	if match {
		f.holdOn = nil
	}
	f.mu.Unlock()
	if match {
		held <- struct{}{}
		<-hold
	}
	return pr, err
}

func (f *fakeForge) nextPR(n int) (forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if pr, ok := f.byNum[n]; ok {
		return pr, nil
	}
	i := min(f.reads, max(len(f.prs), len(f.errs))-1)
	f.reads++
	var pr forge.PR
	var err error
	if i < len(f.prs) {
		pr = f.prs[i]
	}
	if i < len(f.errs) {
		err = f.errs[i]
	}
	return pr, err
}

func (f *fakeForge) Files(context.Context, string, int) ([]string, error) {
	offLoop("Forge.Files")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filesRead++
	if f.filesErr != nil && f.filesRead > f.filesOK && (f.filesFail == 0 || f.filesRead <= f.filesOK+f.filesFail) {
		return nil, f.filesErr
	}
	return f.files, nil
}

func (f *fakeForge) CompleteFiles(context.Context, string, int) ([]forge.FileChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changes, nil
}

// answer replaces the queue with prs, as a post on the forge would.
func (f *fakeForge) answer(prs ...forge.PR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs, f.errs, f.reads = prs, nil, 0
}

// editedBody is what n edits add to the body of an answer.
func editedBody(n int) string { return strings.Repeat("edited\n", n) }

// editBody changes the body of every later answer, so a report on the same head goes to the gate (SCENARIOS GH-111).
func (f *fakeForge) editBody() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits++
}

// answerFor answers every later read of PR pr.Number with pr.
func (f *fakeForge) answerFor(pr forge.PR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byNum == nil {
		f.byNum = map[int]forge.PR{}
	}
	f.byNum[pr.Number] = pr
}

// prCalls is how many PR reads reached the forge, whichever PR they asked for.
func (f *fakeForge) prCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeForge) prReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// fakeGates hands out one forge of kind (GitHub when unset) for every PR of alpha, or fails with err.
type fakeGates struct {
	forge *fakeForge
	kind  forge.Kind
	err   error
	// once fails the next call only.
	once error
	// required are the gate's required check names.
	required []string
	// guard are the gate's quality.guard_paths.
	guard []string
	// ownerList is the gate's gate.owner_paths_file.
	ownerList string
	// verifyRequired is the gate's VerifyRequired.
	verifyRequired bool
	// timing is the gate's TimingCheck.
	timing bool
	// learnPR is the gate's LearnPR.
	learnPR bool
}

func (f *fakeGates) For(_ context.Context, _ config.Project, pr int) (gate.Reader, gate.Target, error) {
	offLoop("Gates.For")
	if err := f.once; err != nil {
		f.once = nil
		return nil, gate.Target{}, err
	}
	if f.err != nil {
		return nil, gate.Target{}, f.err
	}
	kind := f.kind
	if kind == "" {
		kind = forge.KindGitHub
	}
	return f.forge, gate.Target{Kind: kind, Repo: repoAlpha, Number: pr, Base: baseMain, Required: f.required,
		GuardPaths: f.guard, OwnerPathsFile: f.ownerList, VerifyRequired: f.verifyRequired, TimingCheck: f.timing, LearnPR: f.learnPR}, nil
}

// greenPR is an open, mergeable PR whose CI and review passed.
func greenPR() forge.PR {
	return forge.PR{Repo: repoAlpha, Number: prNumber, Title: prTitle, State: forge.StateOpen,
		Mergeable: forge.MergeableYes, HeadSHA: "abc123", HeadBranch: headBranch, BaseBranch: baseMain, Checks: []forge.Check{
			{Name: "ci", State: forge.CheckSuccess, UpdatedAt: epoch},
			{Name: gate.ReviewContext, State: forge.CheckSuccess, UpdatedAt: epoch.Add(time.Minute)}}}
}

func pendingPR() forge.PR {
	pr := greenPR()
	pr.Checks[0].State = forge.CheckPending
	return pr
}

func redPR() forge.PR {
	pr := greenPR()
	pr.Checks[0].State = forge.CheckFailure
	return pr
}

// startAnalysis adds an analysis owner task and waits until its first run works.
func (h *harness) startAnalysis(id model.TaskID) model.Run {
	h.t.Helper()
	task := ownerTask(id)
	task.Shape = model.ShapeAnalysis
	h.addTask(task)
	h.until(h.runIn(RunID(id, 1), model.RunWorking))
	return h.run(RunID(id, 1))
}

// report records res as the run's result, as fanin_report does.
func (h *harness) report(run model.Run, res model.Result) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunResult(ctx, run.ID, res) })
}

// lastDetail is the detail of the task's latest task_state event.
func (h *harness) lastDetail(id model.TaskID) string {
	h.t.Helper()
	d := h.events(id, model.EventTaskState)
	if len(d) == 0 {
		return ""
	}
	return d[len(d)-1]
}

func (h *harness) stopped(agent string) func() bool {
	return func() bool { return slices.Contains(h.rt.stops(), agent) }
}

func (h *harness) hasEvent(id model.TaskID, typ model.EventType) func() bool {
	return func() bool { return len(h.events(id, typ)) > 0 }
}

func TestAnalysisResults(t *testing.T) {
	parallel(t)
	ends := []struct {
		name   string
		res    model.Result
		detail string
	}{
		{"FP-3_nothing_closes_the_pane_and_ends_idle",
			model.Result{Kind: model.ResultNothing, Text: textNoTodo}, IdleDetail + textNoTodo},
	}
	for _, tc := range ends {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.start()
			run := h.startAnalysis("a1")
			h.report(run, tc.res)
			h.until(h.stopped(run.Worker.Agent))
			if got := h.task("a1").State; got != model.TaskDone {
				t.Errorf("task state = %s, want %s", got, model.TaskDone)
			}
			if got := h.lastDetail("a1"); got != tc.detail {
				t.Errorf("task detail = %q, want %q", got, tc.detail)
			}
			if got := h.run(run.ID).State; got != model.RunSucceeded {
				t.Errorf("run state = %s, want %s", got, model.RunSucceeded)
			}
			if n := h.nt.sent(); len(n) != 0 {
				t.Errorf("notes = %v, want none", n)
			}
		})
	}

	t.Run("FP-3_blocked_notifies_ends_blocked_and_keeps_the_pane", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: question})
		h.until(h.hasEvent("a1", model.EventNotified))
		want := BlockedDetail + run.Worker.Agent + ": " + question
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
		if got := h.lastDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		if n := h.nt.sent(); len(n) != 1 || n[0].TaskID != "a1" || n[0].Project != projAlpha || n[0].Text != want {
			t.Errorf("notes = %+v, want one for a1 with %q", n, want)
		}
		if got := h.run(run.ID).State; got != model.RunReported {
			t.Errorf("run state = %s, want %s", got, model.RunReported)
		}
		if s := h.rt.stops(); len(s) != 0 {
			t.Errorf("stopped %v, want the pane kept", s)
		}
	})

	t.Run("FP-3_blocked_with_a_failed_note_still_ends_blocked", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.nt.err = errNoteDown
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: question})
		h.until(h.hasEvent("a1", model.EventNotifyFailed))
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
		if got := h.events("a1", model.EventNotifyFailed); !strings.Contains(got[0], errNoteDown.Error()) {
			t.Errorf("notify_failed = %q, want the cause", got[0])
		}
	})

	t.Run("FP-3_a_pushed_analysis_is_blocked_not_done", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultPushed, Branch: "fix/x"})
		h.until(h.hasEvent("a1", model.EventNotified))
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
		if got := h.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail+run.Worker.Agent+": ") ||
			!strings.Contains(got, string(model.ResultPushed)) {
			t.Errorf("task detail = %q, want blocked naming %s", got, model.ResultPushed)
		}
	})

	t.Run("FP-3_a_pane_that_cannot_close_is_logged_and_the_task_stays_done", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.stopErr = errPaneGone
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultNothing, Text: textNoTodo})
		h.until(h.logged(closeByHnd))
		if got := h.task("a1").State; got != model.TaskDone {
			t.Errorf("task state = %s, want %s", got, model.TaskDone)
		}
	})

	t.Run("FP-3_an_unwritable_end_changes_nothing_and_is_retried", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.fault("tasks", "UPDATE")
		h.report(run, model.Result{Kind: model.ResultNothing, Text: textNoTodo})
		h.until(h.logged(stepFailed))
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state after the fault = %s, want %s", got, model.TaskRunning)
		}
		if s := h.rt.stops(); len(s) != 0 {
			t.Errorf("stopped %v before the end was written", s)
		}
		h.clearFault("tasks", "UPDATE")
		h.advance(RetryAfter)
		h.until(h.stopped(run.Worker.Agent))
		if got := h.task("a1").State; got != model.TaskDone {
			t.Errorf("task state = %s, want %s", got, model.TaskDone)
		}
	})
}

// gateConfig is testConfig with alpha's gate waiting once on pending checks.
func gateConfig() config.Config {
	cfg := testConfig()
	cfg.Projects[0].Gate = config.Gate{GitHub: config.GitHubGate{WatchTimeout: config.Duration(30 * time.Minute),
		MaxWaits: 1}}
	return cfg
}

func TestAnalysisPR(t *testing.T) {
	parallel(t)
	ready := []struct {
		name  string
		files []string
		err   error
		want  string
	}{
		{"GH-11_green_analysis_PR_with_code_is_ready_for_the_owner_go_no_merge",
			[]string{docFile, codeFile}, nil, GateCodeNote},
		{"GH-12_docs_only_analysis_PR_is_ready_as_docs_only", []string{docFile, "README.md"}, nil, GateDocsNote},
		{"GH-12_CLAUDE_md_counts_as_code", []string{docFile, agentFile}, nil, GateCodeNote},
		{"GH-12_unreadable_files_count_as_code", nil, errNoForge, GateCodeNote},
	}
	for _, tc := range ready {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.gates = &fakeGates{forge: &fakeForge{prs: []forge.PR{greenPR()}, files: tc.files, filesErr: tc.err,
				filesOK: 2}} // the token scope check and the gate itself read them first
			h.start()
			run := h.startAnalysis("a1")
			h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
			h.until(h.hasEvent("a1", model.EventGateVerdict))
			v := h.events("a1", model.EventGateVerdict)[0]
			if !strings.HasPrefix(v, ReadyDetail+"#42: GREEN "+prTitle) || !strings.Contains(v, tc.want) {
				t.Errorf("verdict = %q, want ready #42 GREEN with %q", v, tc.want)
			}
			if got := h.task("a1").State; got != model.TaskGating {
				t.Errorf("task state = %s, want %s", got, model.TaskGating)
			}
			if err := owner.New(h.st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler)).Go(t.Context(), "a1"); err != nil {
				t.Errorf("owner go = %v, want the task ready for it", err)
			}
			h.quiet()
			if m := h.events("a1", model.EventMerged); len(m) != 0 {
				t.Errorf("merged %v, want no merge", m)
			}
			if s := h.rt.stops(); len(s) != 0 {
				t.Errorf("stopped %v, want the pane kept while the PR waits", s)
			}
		})
	}

	t.Run("GH-11_red_analysis_PR_moves_to_the_owner_and_notifies", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.gates = &fakeGates{forge: &fakeForge{prs: []forge.PR{redPR()}}}
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.until(h.hasEvent("a1", model.EventNotified))
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
		if got := h.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail+run.Worker.Agent+": #42 RED") {
			t.Errorf("task detail = %q, want blocked #42 RED", got)
		}
	})

	t.Run("GH-11_pending_checks_arm_the_gate_timer_and_read_again", func(t *testing.T) {
		h := newHarness(t, gateConfig())
		f := &fakeForge{prs: []forge.PR{pendingPR(), greenPR()}, files: []string{codeFile}}
		h.gates = &fakeGates{forge: f}
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.until(func() bool { _, ok := h.timers("a1")[gate.TimerWait]; return ok })
		if v := h.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdict %v while the checks run, want none", v)
		}
		h.advance(30 * time.Minute)
		h.until(h.hasEvent("a1", model.EventGateVerdict))
		if got := f.prReads(); got != 2 {
			t.Errorf("PR reads = %d, want 2", got)
		}
		if got := h.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
	})

	t.Run("GH-11_an_unreachable_forge_is_an_error_never_a_verdict", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.gates = &fakeGates{forge: &fakeForge{errs: []error{forge.ErrUnreadable}}}
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		for n := range gate.MaxReadErrors - 1 {
			h.until(func() bool { _, ok := h.timers("a1")[gate.TimerRetry]; return ok })
			h.advance(gate.RetryInterval << n)
		}
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := h.lastDetail("a1"); !strings.HasPrefix(got, GateErrorDetail+"#42: ") {
			t.Errorf("task detail = %q, want %s#42", got, GateErrorDetail)
		}
		if v := h.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdict %v, want none", v)
		}
	})

	t.Run("GH-11_a_project_without_a_gate_reader_errors", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.gates = &fakeGates{err: errNoForge}
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := h.lastDetail("a1"); !strings.Contains(got, errNoForge.Error()) {
			t.Errorf("task detail = %q, want the cause", got)
		}
	})

	t.Run("GH-11_no_gate_seam_leaves_the_PR_for_the_owner_unread", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.until(h.hasEvent("a1", model.EventGateVerdict))
		if v := h.events("a1", model.EventGateVerdict)[0]; v != ReadyDetail+"#42: "+GateUnreadNote {
			t.Errorf("verdict = %q, want %q", v, ReadyDetail+"#42: "+GateUnreadNote)
		}
		if got := h.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
	})
}
