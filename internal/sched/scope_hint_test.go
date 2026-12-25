package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
)

const shotFile = ".shots/login.png"

var errUnreadableFiles = errors.New("forge: file list unreadable")

// hintConfig is widenConfig with scope_mode advise.
func hintConfig() config.Config {
	cfg := widenConfig()
	cfg.Projects[0].ScopeMode = config.ScopeAdvise
	return cfg
}

// postedScopes is the real fanin/scope over the rig's fake forge; it keeps the statuses it posted.
type postedScopes struct {
	*fakeForge
	mu  sync.Mutex
	got []forge.Status
}

func (s *postedScopes) PostStatus(_ context.Context, st forge.Status) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, st)
	return nil
}

func (s *postedScopes) PostScope(ctx context.Context, p config.Project, pr int, head string, task model.Task) (
	scope.Verdict, error) {
	return scope.PostFor(ctx, s, repoAlpha, pr, head, scope.Facts{Allowed: task.AllowedPaths,
		Shared: p.ScopeSharedPaths, Advisory: p.ScopeAdvises(task)})
}

func (s *postedScopes) statuses() []forge.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

// hintRig is a PR rig with an owner whose forge lists files on every PR and that posts the real fanin/scope.
func hintRig(t *testing.T, cfg config.Config, files []string) (*mergeRig, *postedScopes) {
	t.Helper()
	r := prRig(t, cfg)
	r.f.files = files
	sc := &postedScopes{fakeForge: r.f}
	r.scopes = sc
	r.withOwner()
	return r, sc
}

// startFenced adds a PR task with labels on widenBase and waits until its first run works.
func (r *mergeRig) startFenced(id model.TaskID, labels ...string) model.Run {
	r.t.Helper()
	task := ownerTask(id)
	task.AllowedPaths, task.Labels = widenBase, labels
	r.addTask(task)
	r.until(r.runIn(RunID(id, 1), model.RunWorking))
	return r.run(RunID(id, 1))
}

// untouchedScope checks that nothing was asked and the scope stayed as it was.
func (r *mergeRig) untouchedScope(id model.TaskID, asked int) {
	r.t.Helper()
	r.drained()
	if got := r.events(id, model.EventQuestionAsked); len(got) != asked {
		r.t.Errorf("questions asked %q, want %d", got, asked)
	}
	if got := r.events(id, model.EventScopeWidened); len(got) != 0 {
		r.t.Errorf("scope_widened %q, want none", got)
	}
	if d := cmp.Diff(widenBase, r.task(id).AllowedPaths); d != "" {
		r.t.Errorf("allowed_paths (-want +got):\n%s", d)
	}
}

func blockedOn(files []string) model.Result {
	return model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: pushRefusedText, WidenPaths: files}
}

// superseded checks that q was closed by fanind because of the scope mode.
func (r *mergeRig) superseded(q model.OwnerQuestion) {
	r.t.Helper()
	got, err := r.st.Question(r.t.Context(), q.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	if got.Answer != model.ScopeHinted || got.AnsweredBy != model.AnsweredByFanin {
		r.t.Errorf("answer = %q by %s, want it superseded by fanind", got.Answer, got.AnsweredBy)
	}
}

// see SCENARIOS SC-58
func TestScopeHintStatus(t *testing.T) {
	parallel(t)
	t.Run("SC-58_files_outside_post_a_green_status_with_their_number_and_the_PR_merges", func(t *testing.T) {
		r, sc := hintRig(t, hintConfig(), plainFiles)
		r.start()
		run := r.startScoped("a1", widenBase)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.untouchedScope("a1", 0)
		got := sc.statuses()
		if len(got) != 1 || got[0].State != forge.StatusSuccess || !strings.HasPrefix(got[0].Description, "2 file(s) outside") {
			t.Errorf("statuses = %+v, want one success that counts 2 files", got)
		}
		if n := r.rt.sent(run.Worker.Agent); len(n) != 0 {
			t.Errorf("nudges %q, want none", n)
		}
	})
	t.Run("SC-58_an_unreadable_file_list_is_an_error_and_posts_nothing", func(t *testing.T) {
		r, sc := hintRig(t, hintConfig(), nil)
		r.f.filesErr = errUnreadableFiles
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, errUnreadableFiles.Error()) {
			t.Errorf("task detail = %q, want the read error", got)
		}
		if got := sc.statuses(); len(got) != 0 {
			t.Errorf("statuses = %+v, want none", got)
		}
		r.noMerge()
	})
	t.Run("SC-58_enforce_still_widens_a_plain_file", func(t *testing.T) {
		r, sc := hintRig(t, widenConfig(), plainFiles)
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		got := sc.statuses()
		if len(got) != 2 || got[0].State != forge.StatusFailure || got[1].State != forge.StatusSuccess {
			t.Errorf("statuses = %+v, want a failure, then a success after the widening", got)
		}
		if n := r.events("a1", model.EventScopeWidened); len(n) != 1 {
			t.Errorf("scope_widened %q, want one", n)
		}
	})
	t.Run("SC-58_enforce_still_asks_about_a_guard_path", func(t *testing.T) {
		cfg := guardConfig()
		r, _ := hintRig(t, cfg, []string{plainFiles[0]})
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.checkRefused("a1", []string{plainFiles[0]}, scope.RefusedGuard)
	})
}

// see SCENARIOS SC-59
func TestScopeHintBlocked(t *testing.T) {
	parallel(t)
	t.Run("SC-59_a_blocked_report_on_files_outside_is_sent_on_without_a_question", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), nil)
		run := r.pushRefused(plainFiles)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, readmeFile) || !strings.Contains(text, "hint") {
			t.Errorf("nudge = %q, want it to name %s and the hint", text, readmeFile)
		}
		r.untouchedScope("a1", 0)
	})
	t.Run("SC-59_a_worker_that_keeps_reporting_its_scope_is_stuck_after_the_nudges", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), nil)
		run := r.pushRefused(plainFiles)
		for i := 1; i <= ScopeHintNudges; i++ {
			r.backAtWork(run, i)
			r.report(run, blockedOn(plainFiles))
		}
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		q, err := r.st.OpenTaskQuestion(t.Context(), "a1")
		if err != nil || q.Kind == model.QuestionScope {
			t.Errorf("question = %+v, %v, want one that is no scope question", q, err)
		}
	})
	t.Run("SC-59_a_missing_secret_goes_to_the_owner_at_once_whatever_files_it_names", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), nil)
		r.start()
		run := r.startScoped("a1", widenBase)
		res := blockedOn(plainFiles)
		res.Reason, res.Text = model.ReasonNeedsSecret, "the registry token is missing"
		r.report(run, res)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		q, err := r.st.OpenTaskQuestion(t.Context(), "a1")
		if err != nil || q.Kind == model.QuestionScope || q.Cause != model.StopSecret {
			t.Errorf("question = %+v, %v, want one on the secret", q, err)
		}
		if n := r.nudgesNamed(run, prompt.NudgeScopeHint); n != 0 {
			t.Errorf("%d nudges, want none", n)
		}
	})
	t.Run("SC-59_a_scope_question_that_slips_in_is_closed_at_once", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), nil)
		r.start()
		run := r.startScoped("a1", widenBase)
		r.askRecScope(r.questions.(*owner.Service), run, plainFiles, 1)
		r.until(func() bool { return len(r.events("a1", model.EventQuestionAnswered)) == 1 })
		r.until(r.taskIn("a1", model.TaskRunning))
		r.untouchedScope("a1", 1)
	})
	t.Run("SC-59_the_worker_prompt_says_the_list_is_a_hint", func(t *testing.T) {
		for _, tc := range []struct {
			cfg  config.Config
			want bool
		}{{hintConfig(), true}, {widenConfig(), false}} {
			r, _ := hintRig(t, tc.cfg, nil)
			r.start()
			r.startScoped("a1", widenBase)
			specs := r.rt.starts()
			if got := strings.Contains(specs[len(specs)-1].Prompt, prompt.ScopeHintBlock); got != tc.want {
				t.Errorf("mode %q: prompt has the hint block = %t, want %t", tc.cfg.Projects[0].ScopeMode, got, tc.want)
			}
		}
	})
}

// see SCENARIOS SC-60
func TestScopeModeChange(t *testing.T) {
	parallel(t)
	guarded := []string{plainFiles[0]}
	advised := func() config.Config {
		cfg := guardConfig()
		cfg.Projects[0].ScopeMode = config.ScopeAdvise
		return cfg
	}
	t.Run("SC-60_a_reload_closes_the_question_of_a_blocked_run_and_sends_it_on", func(t *testing.T) {
		r, _ := hintRig(t, guardConfig(), nil)
		run := r.pushRefused(guarded)
		q := r.scopeQuestion("a1")
		if err := r.reconfigure(advised()); err != nil {
			t.Fatal(err)
		}
		if text := r.backAtWork(run, 1); !strings.Contains(text, guarded[0]) || !strings.Contains(text, "hint") {
			t.Errorf("nudge = %q, want the file and the hint", text)
		}
		r.superseded(q)
		r.untouchedScope("a1", 1)
	})
	t.Run("SC-60_a_reload_closes_the_question_on_a_PR_and_the_gate_goes_on_green", func(t *testing.T) {
		r, sc := hintRig(t, guardConfig(), guarded)
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		q := r.scopeQuestion("a1")
		if err := r.reconfigure(advised()); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		r.superseded(q)
		r.untouchedScope("a1", 1)
		if got := sc.statuses(); got[len(got)-1].State != forge.StatusSuccess {
			t.Errorf("statuses = %+v, want the last one green", got)
		}
	})
	t.Run("SC-60_a_mode_changed_while_fanind_was_down_closes_the_question_on_the_start", func(t *testing.T) {
		r, _ := hintRig(t, guardConfig(), nil)
		r.pushRefused(guarded)
		q := r.scopeQuestion("a1")
		r.drained()
		r.stop()
		r.cfg = advised()
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskRunning))
		r.superseded(q)
		r.untouchedScope("a1", 1)
	})
	t.Run("SC-60_a_head_pushed_onto_a_gating_PR_goes_on_after_the_reload", func(t *testing.T) {
		cfg, next := guardConfig(), advised()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		next.Projects[0].Gate = cfg.Projects[0].Gate
		r, _ := hintRig(t, cfg, nil)
		r.start()
		r.reviewRound(r.startScoped("a1", widenBase), 1)
		r.drained()
		r.f.mu.Lock()
		r.f.files = guarded
		r.f.mu.Unlock()
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		q := r.scopeQuestion("a1")
		if err := r.reconfigure(next); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskGating))
		r.superseded(q)
		if got := r.startsAt(headSecond); got != 1 {
			t.Errorf("gate starts on the pushed head = %d, want 1", got)
		}
	})
	t.Run("SC-60_a_widening_read_before_the_reload_neither_widens_nor_replaces", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), nil)
		r.start()
		run := r.startScoped("a1", widenBase)
		other := ownerTask("b1")
		other.AllowedPaths = plainFiles
		r.addTask(other)
		r.drained()
		var hinted, fell int
		var err error
		stale := widenConfig().Projects[0]
		r.onLoop(func(ctx context.Context) {
			w := widening{files: plainFiles, hinted: func(context.Context, config.Project) error { hinted++; return nil }}
			err = errors.Join(r.s.weighCompanions(ctx, stale, run, w, nil, nil, nil),
				r.s.replaceChanged(ctx, stale, run, plainFiles, plainFiles, nil, nil,
					func(ctx context.Context) error { fell++; return r.s.hintedDone(ctx, run, w, scope.RefusedOtherTask) }))
		})
		if err != nil || hinted != 2 || fell != 1 {
			t.Errorf("hinted %d, fallbacks %d, err %v; want both reads to end as a hint", hinted, fell, err)
		}
		r.untouchedScope("a1", 0)
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("a1 = %s, want it running, not replaced", got)
		}
	})
	t.Run("SC-60_a_question_of_a_learn_task_stays_open", func(t *testing.T) {
		r, _ := hintRig(t, guardConfig(), nil)
		r.start()
		run := r.startFenced("a1", model.LabelLearn)
		r.report(run, blockedOn(guarded))
		q := r.scopeQuestion("a1")
		if err := r.reconfigure(advised()); err != nil {
			t.Fatal(err)
		}
		r.drained()
		if open := r.scopeQuestion("a1"); open.ID != q.ID {
			t.Errorf("open question = %s, want %s still open", open.ID, q.ID)
		}
	})
}

// see SCENARIOS SC-61
func TestScopeHintFence(t *testing.T) {
	parallel(t)
	for name, tc := range map[string]struct {
		id     model.TaskID
		labels []string
	}{
		"learn":                   {"a1", []string{model.LabelLearn}},
		"webhook":                 {"a1", []string{model.LabelWebhook}},
		"webhook_before_the_mark": {projAlpha + "-issue-7", nil},
	} {
		t.Run("SC-61_a_"+name+"_task_keeps_the_fence_and_is_never_widened", func(t *testing.T) {
			r, sc := hintRig(t, hintConfig(), plainFiles)
			r.start()
			r.report(r.startFenced(tc.id, tc.labels...), donePR)
			q := r.checkRefused(tc.id, plainFiles, scope.RefusedFenced)
			if q.RunID == "" {
				t.Errorf("question %+v, want it on the run", q)
			}
			if got := sc.statuses(); len(got) != 1 || got[0].State != forge.StatusFailure {
				t.Errorf("statuses = %+v, want one failure", got)
			}
			r.noMerge()
		})
	}
}

// leftoverHygiene is the real PR hygiene over the rig's fake forge, on a branch no worktree has checked out.
type leftoverHygiene struct{ f *fakeForge }

type noWorktrees struct{}

func (noWorktrees) Run(context.Context, runtime.Cmd) (runtime.Result, error) {
	return runtime.Result{}, nil
}

func (h leftoverHygiene) Tidy(ctx context.Context, p config.Project, _ model.Task, head forge.PR) (hygiene.Report, error) {
	return hygiene.Tidy{Files: h.f, Runner: noWorktrees{}}.Run(ctx, hygiene.Request{Project: p, Repo: repoAlpha, Head: head})
}

// see SCENARIOS SC-63, SC-64
func TestScopeHintFloor(t *testing.T) {
	parallel(t)
	t.Run("SC-63_a_screenshot_checked_in_by_accident_sends_the_worker_back", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), []string{plainFiles[0], shotFile})
		r.hygiene = leftoverHygiene{r.f}
		r.start()
		run := r.startScoped("a1", widenBase)
		text := r.redRound(run, 1)
		if !strings.Contains(text, shotFile) || strings.Contains(text, plainFiles[0]) {
			t.Errorf("nudge = %q, want only %s", text, shotFile)
		}
		r.noMerge()
	})
	t.Run("SC-63_a_screenshot_the_base_tracks_passes", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), []string{shotFile})
		r.f.contents = map[string]string{shotFile: "png"}
		r.hygiene = leftoverHygiene{r.f}
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})
	t.Run("SC-64_an_owner_path_is_held", func(t *testing.T) {
		const list = "owner-paths.txt"
		r, sc := hintRig(t, hintConfig(), plainFiles)
		r.f.contents = map[string]string{list: readmeFile + "\n"}
		r.gates.(*fakeGates).ownerList = list
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		if got := sc.statuses(); len(got) != 1 || got[0].State != forge.StatusSuccess {
			t.Errorf("statuses = %+v, want fanin/scope green", got)
		}
		r.noMerge()
	})
	t.Run("SC-64_a_loosened_guard_path_is_held", func(t *testing.T) {
		const lintFile = ".golangci.yml"
		r, sc := hintRig(t, hintConfig(), []string{lintFile})
		r.f.patches = []forge.FilePatch{{Path: lintFile, Patch: "@@ -1 +0,0 @@\n-    - errcheck\n"}}
		r.gates.(*fakeGates).guard = []string{lintFile}
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		if got := sc.statuses(); len(got) != 1 || got[0].State != forge.StatusSuccess {
			t.Errorf("statuses = %+v, want fanin/scope green", got)
		}
		r.noMerge()
	})
}
