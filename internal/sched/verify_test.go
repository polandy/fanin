package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
)

const (
	testVerifySkill   = "verify-web"
	testVerifyFailMsg = "the login form rejects a valid password"
	testVerifyEvDir   = "/state/runs/a1-1/evidence"
	testVerifyFeature = "login"
)

var errVerify = errors.New("verify agent did not start")

// fakeVerifier records each verify run and answers from outcomes and errs in turn; a run that returns an outcome
// makes the forge answer its entry of posts, as the posted status would. With hold set, the first run signals held and
// waits for hold to close.
type fakeVerifier struct {
	mu       sync.Mutex
	f        *fakeForge
	rv       *fakeReviewer
	heads    []string
	reviewed []int
	errs     []error
	outcomes []VerifyOutcome
	posts    []forge.PR
	hold     chan struct{}
	held     chan struct{}
}

func (v *fakeVerifier) Verify(ctx context.Context, _ config.Project, _ model.Run, pr int, gated string) (VerifyOutcome, error) {
	head, err := v.f.PR(ctx, repoAlpha, pr)
	if err != nil {
		return VerifyOutcome{}, err
	}
	v.mu.Lock()
	i := len(v.heads)
	v.heads = append(v.heads, gated)
	n := 0
	if v.rv != nil {
		n = len(v.rv.reviewed())
	}
	v.reviewed = append(v.reviewed, n)
	v.mu.Unlock()
	if v.hold != nil && i == 0 {
		v.held <- struct{}{}
		select {
		case <-v.hold:
		case <-ctx.Done():
			return VerifyOutcome{}, ctx.Err()
		}
	}
	if i < len(v.errs) && v.errs[i] != nil {
		return VerifyOutcome{}, v.errs[i]
	}
	if i < len(v.posts) && v.posts[i].HeadSHA != "" {
		v.f.answer(v.posts[i])
	}
	out := VerifyOutcome{Head: head.HeadSHA, Verdict: verify.VerdictPass}
	if i < len(v.outcomes) {
		out = v.outcomes[i]
		if out.Head == "" {
			out.Head = head.HeadSHA
		}
	}
	return out, nil
}

func (v *fakeVerifier) verified() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.heads)
}

func (v *fakeVerifier) reviewsBefore() []int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.reviewed)
}

// noVerifyPR has green CI at head and neither a verify nor a review status.
func noVerifyPR(head string) forge.PR { return noReviewPR(head) }

// withVerify is pr with a fanin/verify status of state on its head.
func withVerify(pr forge.PR, state forge.CheckState) forge.PR {
	desc := "pass"
	if state == forge.CheckFailure {
		desc = "fail: see evidence in fanin"
	}
	pr.Checks = append(slices.Clone(pr.Checks), forge.Check{Name: gate.VerifyContext, State: state, Description: desc,
		UpdatedAt: epoch.Add(30 * time.Second)})
	return pr
}

// verifyRig is a review rig of a project whose verify is required, with a fake verifier and reviewer.
func verifyRig(t *testing.T, first forge.PR, posts ...forge.PR) (*mergeRig, *fakeVerifier, *fakeReviewer) {
	t.Helper()
	return verifyRigWith(t, mergeConfig(), first, posts...)
}

// verifyRigWith is verifyRig on cfg.
func verifyRigWith(t *testing.T, cfg config.Config, first forge.PR, posts ...forge.PR) (*mergeRig, *fakeVerifier, *fakeReviewer) {
	t.Helper()
	cfg.Projects[0].VerifyRun = &config.VerifyRun{Skill: testVerifySkill, RequiredFor: []string{"**"}}
	r := prRig(t, cfg, first)
	rv := &fakeReviewer{f: r.f}
	v := &fakeVerifier{f: r.f, rv: rv, posts: posts}
	r.reviewer, r.verifier = rv, v
	r.gates.(*fakeGates).verifyRequired = true
	return r, v, rv
}

// verifyAsks counts the failed verify runs whose log line is written.
func (r *mergeRig) verifyAsks() func() int {
	return func() int { return strings.Count(r.logs.String(), VerifyFailed) }
}

// askedAbout counts the task_state events of task id whose detail contains text, the moves that ask the owner.
func (r *mergeRig) askedAbout(id model.TaskID, text string) int {
	n := 0
	for _, d := range r.events(id, model.EventTaskState) {
		if strings.Contains(d, text) {
			n++
		}
	}
	return n
}

// see SCENARIOS VF-61: the worker of a task on a worker host gets the findings of a failed verify run, and is told
// that the evidence is on the control host.
func TestVF61AFailedVerifyReturnsToTheWorkerOnItsHost(t *testing.T) {
	cfg := mergeConfig()
	cfg.Hosts = map[string]config.Host{hostFar: {Name: hostFar, Address: rhFarAddr}}
	p := &cfg.Projects[0]
	p.Host, p.Hosts, p.WorkerRuntime = config.HostLocal, []string{config.HostLocal, hostFar}, config.WorkerRuntimeHC
	r, v, _ := verifyRigWith(t, cfg, noVerifyPR(headFirst), withVerify(noVerifyPR(headFirst), forge.CheckFailure))
	r.files = Files{Dir: t.TempDir(), DaemonURL: testDaemonURL, Remotes: map[string]RemoteHost{
		hostFar: {FS: &fakeHost{}, FaninPath: testFanin, Workdir: testWorkdir, TunnelPort: testTunnel}}}
	r.remoteHosts, r.baseFeed = map[string]bool{hostFar: true}, &fakeFeed{}
	r.far = &fakeHosts{states: map[string]model.HostState{hostFar: model.HostUp}}
	v.outcomes = []VerifyOutcome{{Verdict: verify.VerdictFail, Reasons: []string{testVerifyFailMsg}, Evidence: testVerifyEvDir}}
	r.start()
	// The first task takes the control host, so the spread puts the second on the worker host.
	r.startPR("a0", "")
	run := r.startPR("a1", "")
	if got := r.task("a1").Host; got != hostFar {
		t.Fatalf("task host = %q, want %s", got, hostFar)
	}
	text := r.redRound(run, 1)
	for _, want := range []string{testVerifyFailMsg, "evidence on the control host: " + testVerifyEvDir} {
		if !strings.Contains(text, want) {
			t.Errorf("nudge = %q, want it to contain %q", text, want)
		}
	}
	if diff := cmp.Diff([]string{headFirst}, v.verified()); diff != "" {
		t.Errorf("verified heads (-want +got):\n%s", diff)
	}
}

// see SCENARIOS VF-10
func TestVerifyStage(t *testing.T) {
	parallel(t)
	t.Run("VF-10_green_CI_without_a_verify_runs_one_verify_before_the_review_and_merges", func(t *testing.T) {
		ok := withVerify(noVerifyPR(headFirst), forge.CheckSuccess)
		r, v, rv := verifyRig(t, noVerifyPR(headFirst), ok, forge.PR{})
		rv.posts = []forge.PR{greenAt(headFirst)}
		// The review's status lands on top of the verify status.
		rv.posts[0].Checks = append(rv.posts[0].Checks, ok.Checks[len(ok.Checks)-1])
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, v.verified()); diff != "" {
			t.Errorf("verified heads (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]int{0}, v.reviewsBefore()); diff != "" {
			t.Errorf("reviews run before the verify (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
	})

	t.Run("VF-10_a_new_head_gets_a_new_verify_and_no_merge_without_a_pass_for_it", func(t *testing.T) {
		pushed := withVerify(noVerifyPR(headPushed), forge.CheckSuccess)
		pushed.Checks = append(pushed.Checks, greenAt(headPushed).Checks[1])
		r, v, _ := verifyRig(t, withVerify(noVerifyPR(headFirst), forge.CheckSuccess), pushed)
		r.f.prs = []forge.PR{noVerifyPR(headPushed)}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headPushed}, v.verified()); diff != "" {
			t.Errorf("verified heads (-want +got):\n%s", diff)
		}
	})

	t.Run("VF-10_pending_CI_runs_no_verify_yet", func(t *testing.T) {
		pending := noVerifyPR(headFirst)
		pending.Checks[0].State = forge.CheckPending
		r, v, _ := verifyRig(t, pending)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.f.prReads() >= 1 })
		if got := v.verified(); len(got) != 0 {
			t.Errorf("verified heads = %v, want none while CI is pending", got)
		}
	})

	t.Run("VF-10_red_CI_is_nudged_as_CI_and_runs_no_verify", func(t *testing.T) {
		red := noVerifyPR(headFirst)
		red.Checks[0].State = forge.CheckFailure
		r, v, _ := verifyRig(t, red)
		r.start()
		run := r.startPR("a1", "")
		if text := r.redRound(run, 1); !strings.Contains(text, "failed: ci") {
			t.Errorf("nudge = %q, want the failed CI", text)
		}
		if got := v.verified(); len(got) != 0 {
			t.Errorf("verified heads = %v, want none on red CI", got)
		}
		if diff := cmp.Diff([]string{string(prompt.NudgeFix)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("worker_nudged (-want +got):\n%s", diff)
		}
	})

	t.Run("VF-10_a_verify_run_takes_no_worker_slot", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 2, 2
		r, v, _ := verifyRigWith(t, cfg, noVerifyPR(headFirst))
		v.hold, v.held = make(chan struct{}), make(chan struct{}, 1)
		r.addTask(ownerTask("a0"))
		r.sql(`UPDATE tasks SET state = 'done' WHERE id = 'a0'`)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(v.held)
		stacked := ownerTask("a2")
		stacked.After = []model.TaskID{"a0"}
		r.addTask(stacked)
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		if got := r.run(RunID("a2", 1)).Slot; got != 2 {
			t.Errorf("slot of a2 = %d, want 2 while a1 is verified", got)
		}
		close(v.hold)
		r.until(func() bool { return len(v.verified()) == 1 })
	})
}

// see SCENARIOS VF-11
func TestVerifyFailNudge(t *testing.T) {
	parallel(t)
	failed := func(head string) forge.PR { return withVerify(noVerifyPR(head), forge.CheckFailure) }
	t.Run("VF-11_a_failed_verify_nudges_the_worker_with_the_findings_and_the_evidence_location", func(t *testing.T) {
		r, v, rv := verifyRig(t, noVerifyPR(headFirst), failed(headFirst))
		v.outcomes = []VerifyOutcome{{Verdict: verify.VerdictFail, Reasons: []string{testVerifyFailMsg}, Evidence: testVerifyEvDir}}
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		for _, want := range []string{testVerifyFailMsg, testVerifyEvDir} {
			if !strings.Contains(text, want) {
				t.Errorf("nudge = %q, want it to contain %q", text, want)
			}
		}
		if diff := cmp.Diff([]string{string(prompt.NudgeVerify)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("worker_nudged (-want +got):\n%s", diff)
		}
		if got := r.run(run.ID).Budget.FixRounds; got != 1 {
			t.Errorf("fix rounds = %d, want 1: a verify nudge counts as a fix round", got)
		}
		if got := rv.reviewed(); len(got) != 0 {
			t.Errorf("reviewed heads = %v, want none before the verify passes", got)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
		pass := withVerify(noVerifyPR(headPushed), forge.CheckSuccess)
		pass.Checks = append(pass.Checks, greenAt(headPushed).Checks[1])
		r.f.answer(pass)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, v.verified()); diff != "" {
			t.Errorf("verified heads (-want +got):\n%s", diff)
		}
	})

	t.Run("VF-11_a_failed_verify_comes_before_a_review_that_is_not_ready", func(t *testing.T) {
		pr := failed(headFirst)
		pr.Checks = append(pr.Checks, forge.Check{Name: gate.ReviewContext, State: forge.CheckFailure,
			Description: "a blocker", UpdatedAt: epoch.Add(time.Minute)})
		r, _, _ := verifyRig(t, pr)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		if diff := cmp.Diff([]string{string(prompt.NudgeVerify)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("worker_nudged (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS VF-12
func TestVerifySkillBroken(t *testing.T) {
	parallel(t)
	broken := VerifyOutcome{Verdict: verify.VerdictSkillBroken, Reasons: []string{"the dev server never came up"},
		Features: []string{testVerifyFeature}, Evidence: testVerifyEvDir}
	t.Run("VF-12_skill_broken_nudges_no_worker_queues_one_maintenance_task_and_asks_the_owner_once", func(t *testing.T) {
		r, v, _ := verifyRig(t, noVerifyPR(headFirst))
		v.outcomes = []VerifyOutcome{broken}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.quiet()
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("worker prompts = %q, want none for a broken skill", got)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		if n := r.askedAbout("a1", "verify skill"); n != 1 {
			t.Errorf("owner asked %d times, want once", n)
		}
		var maint []model.Task
		tasks, err := r.st.ProjectTasks(t.Context(), projAlpha)
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range tasks {
			if slices.Contains(task.Labels, model.LabelVerifyMaintain) {
				maint = append(maint, task)
			}
		}
		if len(maint) != 1 {
			t.Fatalf("maintenance tasks = %d, want one", len(maint))
		}
		m := maint[0]
		if m.Shape != model.ShapePR || !m.OwnerTask {
			t.Errorf("maintenance task shape %s owner_task %v, want a PR owner task", m.Shape, m.OwnerTask)
		}
		for _, want := range []string{testVerifySkill, testVerifyFeature} {
			if !strings.Contains(m.Title, want) {
				t.Errorf("maintenance title = %q, want it to name %q", m.Title, want)
			}
		}
		if diff := cmp.Diff([]string{".claude/skills/" + testVerifySkill + "/**"}, m.AllowedPaths); diff != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", diff)
		}
		if want := fmt.Sprintf("at most %d paths or globs", pathglob.MaxPaths); !strings.Contains(m.Prompt, want) {
			t.Errorf("maintenance prompt lacks %q:\n%s", want, m.Prompt)
		}
		r.advance(gate.RetryInterval)
		r.advance(gate.WatchInterval)
		r.quiet()
		if diff := cmp.Diff([]string{headFirst}, v.verified()); diff != "" {
			t.Errorf("verified heads (-want +got):\n%s", diff)
		}
		if n := r.askedAbout("a1", "verify skill"); n != 1 {
			t.Errorf("owner asked %d times after the retries, want once", n)
		}
	})
}

// see SCENARIOS VF-30
func TestVerifyAttempts(t *testing.T) {
	parallel(t)
	t.Run("VF-30_a_failed_run_is_retried_and_the_last_failed_attempt_asks_the_owner", func(t *testing.T) {
		r, v, _ := verifyRig(t, noVerifyPR(headFirst))
		v.errs = []error{errVerify, errVerify, errVerify}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		asks := r.verifyAsks()
		for attempt := 1; attempt < VerifyAttempts; attempt++ {
			r.until(func() bool { return asks() == attempt })
			if got := r.task("a1").State; got != model.TaskGating {
				t.Fatalf("task state after attempt %d = %s, want %s", attempt, got, model.TaskGating)
			}
			r.advance(gate.RetryInterval)
		}
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.quiet()
		if diff := cmp.Diff([]string{headFirst, headFirst, headFirst}, v.verified()); diff != "" {
			t.Errorf("verified heads (-want +got):\n%s", diff)
		}
		if n := r.askedAbout("a1", "fanin verify of head"); n != 1 {
			t.Errorf("owner asked %d times, want once", n)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("worker prompts = %q, want none", got)
		}
		r.noMerge()
	})

	t.Run("VF-30_an_unreadable_verify_is_an_error_never_a_pass", func(t *testing.T) {
		r, v, _ := verifyRig(t, noVerifyPR(headFirst), withVerify(noVerifyPR(headFirst), forge.CheckSuccess))
		v.errs = []error{errVerify}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.verifyAsks()() == 1 })
		if logs := r.logs.String(); !strings.Contains(logs, errVerify.Error()) {
			t.Errorf("log lacks %q:\n%s", errVerify, logs)
		}
		r.noMerge()
	})
}

// see SCENARIOS VF-50
func TestVerifyStaleEvidenceIsFaninsFault(t *testing.T) {
	parallel(t)
	t.Run("VF-50_a_stale_evidence_dir_counts_no_attempt_and_sets_no_hold", func(t *testing.T) {
		r, v, _ := verifyRig(t, noVerifyPR(headFirst))
		stale := fmt.Errorf("%w: runs/r/evidence/1 holds a verify.json already", verify.ErrStale)
		v.errs = []error{stale, stale, stale}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		ended := func() int {
			l := r.logs.String()
			return strings.Count(l, VerifyStale) + strings.Count(l, VerifyFailed) + strings.Count(l, VerifyCapped)
		}
		for n := 1; n <= VerifyAttempts; n++ {
			r.until(func() bool { return ended() == n })
			r.advance(gate.RetryInterval)
		}
		r.quiet()
		if n := strings.Count(r.logs.String(), VerifyStale); n != VerifyAttempts {
			t.Errorf("%d %q lines, want %d", n, VerifyStale, VerifyAttempts)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
		if n := strings.Count(r.logs.String(), VerifyFailed) + strings.Count(r.logs.String(), VerifyCapped); n != 0 {
			t.Errorf("%d stale runs counted as failed verify attempts, want none", n)
		}
		if n := r.askedAbout("a1", "fanin verify of head"); n != 0 {
			t.Errorf("owner asked %d times, want none", n)
		}
		hs, err := r.st.Holds(t.Context(), projAlpha)
		if err != nil {
			t.Fatal(err)
		}
		if len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})
}

// see SCENARIOS VF-46
func TestVerifyPermissionDenied(t *testing.T) {
	parallel(t)
	t.Run("VF-46_a_permission_denial_asks_the_owner_at_once_as_fanin's_config_error_not_the_skill", func(t *testing.T) {
		r, v, _ := verifyRig(t, noVerifyPR(headFirst))
		v.errs = []error{fmt.Errorf("%w: bash start.sh", verify.ErrPermissionDenied)}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.quiet()
		if diff := cmp.Diff([]string{headFirst}, v.verified()); diff != "" {
			t.Errorf("verified heads (-want +got):\n%s", diff)
		}
		if n := r.askedAbout("a1", "fanin config error"); n != 1 {
			t.Errorf("owner asked %d times about a fanin config error, want once", n)
		}
		if n := r.askedAbout("a1", "verify skill"); n != 0 {
			t.Errorf("owner asked %d times about the verify skill, want none", n)
		}
		tasks, err := r.st.ProjectTasks(t.Context(), projAlpha)
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range tasks {
			if slices.Contains(task.Labels, model.LabelVerifyMaintain) {
				t.Errorf("maintenance task %s queued for a permission denial", task.ID)
			}
		}
		r.noMerge()
	})
}

// see SCENARIOS VF-31
func TestVerifyAbsentIsUnchanged(t *testing.T) {
	parallel(t)
	t.Run("VF-31_a_project_without_verify_merges_as_before_and_runs_no_verify", func(t *testing.T) {
		r := prRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		rv := &fakeReviewer{f: r.f, posts: []forge.PR{greenAt(headFirst)}}
		v := &fakeVerifier{f: r.f}
		r.reviewer, r.verifier = rv, v
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := v.verified(); len(got) != 0 {
			t.Errorf("verified heads = %v, want none: verify is not required", got)
		}
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("VF-31_a_project_without_a_verifier_is_not_asked_for_one", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
	})
}

// lockVerifier is a verifier that holds the project's verify lock as the real one does: a run of another PR while
// the lock is held ends ErrRunBusy, and the run of PR holdPR keeps the lock until release closes. A pass answers the
// forge with the posted status.
type lockVerifier struct {
	mu      sync.Mutex
	f       *fakeForge
	prs     map[int]forge.PR
	holdPR  int
	holder  int
	busy    map[int]int
	ran     []int
	held    chan struct{}
	release chan struct{}
}

func (v *lockVerifier) Verify(ctx context.Context, p config.Project, _ model.Run, pr int, head string) (VerifyOutcome, error) {
	v.mu.Lock()
	if v.holder != 0 {
		v.busy[pr]++
		v.mu.Unlock()
		return VerifyOutcome{}, fmt.Errorf("%w: project %q: %w; verify again once it ends", verify.ErrRunBusy, p.Name,
			store.ErrLockHeld)
	}
	v.holder = pr
	v.mu.Unlock()
	if pr == v.holdPR {
		v.held <- struct{}{}
		select {
		case <-v.release:
		case <-ctx.Done():
		}
	}
	v.mu.Lock()
	v.holder = 0
	v.ran = append(v.ran, pr)
	v.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return VerifyOutcome{}, err
	}
	v.f.answerFor(withVerify(v.prs[pr], forge.CheckSuccess))
	return VerifyOutcome{Head: head, Verdict: verify.VerdictPass}, nil
}

func (v *lockVerifier) busyOn(pr int) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.busy[pr]
}

func (v *lockVerifier) runs() []int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.ran)
}

// see SCENARIOS VF-51
func TestVerifyLockHeldWaits(t *testing.T) {
	parallel(t)
	t.Run("VF-51_a_verify_that_finds_the_project_lock_held_waits_and_counts_no_attempt", func(t *testing.T) {
		const first, second = 51, 52
		r, _, _ := verifyRig(t, noVerifyPR(headFirst))
		v := &lockVerifier{f: r.f, prs: map[int]forge.PR{}, holdPR: first, busy: map[int]int{}, held: make(chan struct{}, 1),
			release: make(chan struct{})}
		r.verifier = v
		release := sync.OnceFunc(func() { close(v.release) })
		t.Cleanup(release)
		for _, n := range []int{first, second} {
			pr := noVerifyPR(fmt.Sprintf("head%d", n))
			pr.Number, pr.HeadBranch = n, fmt.Sprintf("feat/verify-%d", n)
			r.f.answerFor(pr)
			v.prs[n] = pr
		}
		r.start()
		a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
		r.report(a1, model.Result{Kind: model.ResultDonePR, PR: first})
		r.await(v.held)
		r.report(a2, model.Result{Kind: model.ResultDonePR, PR: second})
		verifying := func() bool {
			ls, err := r.st.Leases(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return slices.ContainsFunc(ls, func(l store.Lease) bool { return l.TaskID == "a2" && l.Kind == model.LeaseVerify })
		}
		for n := 1; n <= VerifyAttempts; n++ {
			r.until(func() bool { return v.busyOn(second) == n && !verifying() })
			if n < VerifyAttempts {
				r.advance(gate.RetryInterval)
			}
		}
		r.quiet()
		if hs := r.holds(); len(hs) != 0 {
			t.Fatalf("holds after %d busy attempts = %+v, want none", VerifyAttempts, hs)
		}
		if n := strings.Count(r.logs.String(), VerifyFailed) + strings.Count(r.logs.String(), VerifyCapped); n != 0 {
			t.Errorf("%d busy attempts counted as failed verify runs, want none", n)
		}
		if n := r.askedAbout("a2", "fanin verify of head"); n != 0 {
			t.Errorf("owner asked %d times, want none", n)
		}
		release()
		r.until(func() bool { return slices.Contains(v.runs(), second) })
		r.quiet()
		if diff := cmp.Diff([]int{first, second}, v.runs()); diff != "" {
			t.Errorf("verify runs (-want +got):\n%s", diff)
		}
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds after the verify of #%d = %+v, want none", second, hs)
		}
	})
}

// see SCENARIOS VF-60
func TestVerifyStatusLandsLate(t *testing.T) {
	parallel(t)
	t.Run("VF-60_a_verified_head_without_its_status_waits_and_merges_when_it_lands", func(t *testing.T) {
		ok := withVerify(noVerifyPR(headFirst), forge.CheckSuccess)
		// The verify run ends, but the forge still shows no verify status for the head.
		r, v, _ := verifyRig(t, noVerifyPR(headFirst), noVerifyPR(headFirst))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool {
			return strings.Contains(r.logs.String(), awaitsStatusLog) || r.askedAbout("a1", "no verify for head") > 0
		})
		if !strings.Contains(r.logs.String(), awaitsStatusLog) {
			t.Fatalf("no wait logged; the gate gave up on the head instead")
		}
		if got := r.askedAbout("a1", "no verify for head"); got != 0 {
			t.Errorf("owner asked %d times while the verify status is on its way, want none", got)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		// The status lands; the armed re-gate reads it and the task merges.
		green := greenAt(headFirst)
		green.Checks = append(green.Checks, ok.Checks[len(ok.Checks)-1])
		r.f.answer(green)
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, v.verified()); diff != "" {
			t.Errorf("verified heads (-want +got):\n%s", diff)
		}
		if got := r.askedAbout("a1", "no verify for head"); got != 0 {
			t.Errorf("owner asked %d times, want none", got)
		}
	})
}

// awaitsStatusLog is the line the gate logs while a verified head's status is not readable yet.
const awaitsStatusLog = "its status is not on the head yet"
