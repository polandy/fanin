package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	companionFile  = "api/schema.json"
	ownerList      = ".fanin/owner-paths"
	gateList       = "internal/gate/\n"
	weighedLog     = "scope question weighed by fanind"
	companionScope = "internal/scope/scope.go"
)

var errBase = errors.New("git fetch: exit 128")

// baseBranchWork is a fakeBranchWork that answers BaseFile with body or err.
type baseBranchWork struct {
	*fakeBranchWork
	body string
	err  error
	// host is the one of the last read.
	host string
}

func (b *baseBranchWork) BaseFile(_ context.Context, p config.Project, _ string) ([]byte, error) {
	offLoop("BranchWork.BaseFile")
	b.host = p.Host
	return []byte(b.body), b.err
}

// heldBase holds each BaseFiles call: it signals in and waits for out.
type heldBase struct {
	*fakeClashes
	in, out chan struct{}
}

func (h *heldBase) BaseFiles(ctx context.Context, p config.Project) ([]string, error) {
	h.in <- struct{}{}
	<-h.out
	return h.fakeClashes.BaseFiles(ctx, p)
}

// companionConfig is widenConfig with a rule from the scope package to api/.
func companionConfig() config.Config {
	cfg := widenConfig()
	cfg.Projects[0].ScopeCompanions = []config.ScopeCompanion{{When: "internal/scope/**", Allow: "api/**"}}
	return cfg
}

// companionRig is replaceRig with b1 holding companionFile and a base branch that has it, wired by edit.
func companionRig(t *testing.T, cfg config.Config, edit func(r *mergeRig, cl *fakeClashes)) (*mergeRig, model.Run) {
	t.Helper()
	r, _ := widenRig(t, cfg, nil)
	r.withOwner()
	r.bw = &fakeBranchWork{rt: r.rt, changed: []string{companionFile}}
	r.branches = r.bw
	cl := &fakeClashes{base: []string{companionFile, companionScope}}
	r.clashes = cl
	if edit != nil {
		edit(r, cl)
	}
	r.start()
	b := withPaths("b1", companionFile)
	b.State = model.TaskPaused
	r.addTask(b)
	return r, r.startScoped("a1", widenBase)
}

// heldRig is companionRig with its base read held; fail is that read's error.
func heldRig(t *testing.T, fail error) (*mergeRig, model.Run, *heldBase) {
	t.Helper()
	held := &heldBase{in: make(chan struct{}, 1), out: make(chan struct{})}
	r, run := companionRig(t, companionConfig(), func(r *mergeRig, cl *fakeClashes) {
		cl.baseFail = fail
		held.fakeClashes = cl
		r.clashes = held
	})
	return r, run, held
}

// reading waits until held holds a base read.
func (r *mergeRig) reading(held *heldBase) {
	r.t.Helper()
	r.untilOff(func() bool {
		select {
		case <-held.in:
			return true
		default:
			return false
		}
	})
}

// checkCompanion checks that a1 took companionFile by rule while b1 kept its scope and gained no after.
func (r *mergeRig) checkCompanion(rule string) {
	r.t.Helper()
	r.until(func() bool { return len(r.events("a1", model.EventScopeWidened)) == 1 })
	r.drained()
	a1, b1 := r.task("a1"), r.task("b1")
	if d := cmp.Diff(append(slices.Clone(widenBase), companionFile), a1.AllowedPaths); d != "" {
		r.t.Errorf("a1 allowed_paths (-want +got):\n%s", d)
	}
	if a1.State != model.TaskRunning || len(r.newTasks()) != 0 {
		r.t.Errorf("a1 %s, new tasks %+v; want it running and no replacement", a1.State, r.newTasks())
	}
	if d := cmp.Diff([]string{companionFile}, b1.AllowedPaths); d != "" || len(b1.After) != 0 {
		r.t.Errorf("b1 after %v, allowed_paths (-want +got):\n%s", b1.After, d)
	}
	ds, err := r.st.Decisions(r.t.Context(), false)
	if err != nil {
		r.t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].DecidedBy != model.ActorFanind || !strings.Contains(ds[0].Why, rule) {
		r.t.Errorf("decisions = %+v, want one by fanind naming %q", ds, rule)
	}
}

// checkLeftOpen checks that fanind weighed the question, left it open and kept a1.
func (r *mergeRig) checkLeftOpen(rule scope.Refusal) {
	r.t.Helper()
	r.until(r.logged(weighedLog))
	if q := r.openScopeQuestion(); q.Kind != model.QuestionScope {
		r.t.Errorf("open question = %+v, want the scope question", q)
	}
	if !strings.Contains(r.logs.String(), string(rule)) {
		r.t.Errorf("log lacks the rule %q:\n%s", rule, r.logs.String())
	}
	if d := cmp.Diff(widenBase, r.task("a1").AllowedPaths); d != "" {
		r.t.Errorf("a1 allowed_paths (-want +got):\n%s", d)
	}
	if got := r.newTasks(); len(got) != 0 || r.task("a1").State == model.TaskCanceled {
		r.t.Errorf("a1 %s, new tasks %+v; want no replacement", r.task("a1").State, got)
	}
}

// see SCENARIOS SC-37
func TestScopeCompanionSC37(t *testing.T) {
	const rule = "scope_companions internal/scope/** -> api/**"
	t.Run("SC-37_a_scope_question_on_a_held_companion_is_answered_by_fanind", func(t *testing.T) {
		r, run := companionRig(t, companionConfig(), nil)
		r.askScope(run, []string{companionFile})
		r.checkCompanion(rule)
	})
	t.Run("SC-37_a_refused_push_on_a_held_companion_is_widened_and_the_worker_nudged", func(t *testing.T) {
		r, run := companionRig(t, companionConfig(), nil)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: pushRefusedText,
			WidenPaths: []string{companionFile}})
		if got := r.nudgedWith(run, 1); !strings.Contains(got, companionFile) {
			t.Errorf("nudge = %q, want it to name %s", got, companionFile)
		}
		r.checkCompanion(rule)
	})
	t.Run("SC-37_a_file_without_a_rule_queues_the_replacement_as_today", func(t *testing.T) {
		r, run := companionRig(t, widenConfig(), nil)
		r.askScope(run, []string{companionFile})
		r.checkReplaced([]string{companionFile})
	})
	disjointConfig := func(cfg config.Config) config.Config {
		cfg.Projects[0].Serial, cfg.Projects[0].SerialParallel = true, config.SerialParallelDisjoint
		return cfg
	}
	t.Run("SC-37_a_disjoint_serial_project_takes_the_companion_too", func(t *testing.T) {
		r, run := companionRig(t, disjointConfig(companionConfig()), nil)
		r.askScope(run, []string{companionFile})
		r.checkCompanion(rule)
	})
	t.Run("SC-37_a_disjoint_serial_project_without_a_rule_asks_the_owner", func(t *testing.T) {
		r, run := companionRig(t, disjointConfig(widenConfig()), nil)
		r.askScope(run, []string{companionFile})
		r.checkLeftOpen(scope.RefusedSerialHolder)
	})
	t.Run("SC-37_an_optimistic_serial_project_takes_the_companion_too", func(t *testing.T) {
		cfg := disjointConfig(companionConfig())
		cfg.Projects[0].SerialParallel = config.SerialParallelOptimistic
		r, run := companionRig(t, cfg, nil)
		r.askScope(run, []string{companionFile})
		r.checkCompanion(rule)
	})
	t.Run("SC-37_a_reload_applies_new_rules", func(t *testing.T) {
		r, run := companionRig(t, widenConfig(), nil)
		if err := r.reconfigure(companionConfig()); err != nil {
			t.Fatal(err)
		}
		r.askScope(run, []string{companionFile})
		r.checkCompanion(rule)
	})
	t.Run("SC-37_a_question_answered_while_the_base_is_read_is_left_alone", func(t *testing.T) {
		r, run, held := heldRig(t, nil)
		r.askScope(run, []string{companionFile})
		r.reading(held)
		q, err := r.st.OpenTaskQuestion(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		answer(t, r.questions.(*owner.Service), "a1", q, "2")
		close(held.out)
		r.drained()
		if got := r.events("a1", model.EventQuestionAnswered); len(got) != 1 {
			t.Errorf("answers %q, want the owner's alone", got)
		}
		if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened %q, want none", got)
		}
	})
}

// see SCENARIOS SC-37
func TestScopeCoveredDuringReadSC37(t *testing.T) {
	for name, fail := range map[string]error{
		"SC-37_files_the_owner_added_while_the_base_is_read_nudge_the_worker":        nil,
		"SC-37_files_the_owner_added_nudge_the_worker_also_when_the_base_read_fails": errBase,
	} {
		t.Run(name, func(t *testing.T) {
			r, run, held := heldRig(t, fail)
			r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: pushRefusedText,
				WidenPaths: []string{companionFile}})
			r.reading(held)
			if err := r.questions.(*owner.Service).WidenScope(t.Context(), "a1", []string{companionFile}, ""); err != nil {
				t.Fatal(err)
			}
			close(held.out)
			r.drained()
			if got := r.rt.sent(run.Worker.Agent); len(got) != 1 || !strings.Contains(got[0], companionFile) {
				t.Errorf("nudges = %q, want one naming %s", got, companionFile)
			}
			if got := r.run(run.ID).State; got != model.RunWorking {
				t.Errorf("run = %s, want %s", got, model.RunWorking)
			}
			if got := r.events("a1", model.EventScopeWidened); len(got) != 1 {
				t.Errorf("scope_widened %q, want the owner's alone", got)
			}
			if _, err := r.st.OpenTaskQuestion(t.Context(), "a1"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("open question: %v, want none", err)
			}
			if fail != nil && !strings.Contains(r.logs.String(), fail.Error()) {
				t.Errorf("log lacks the read error %q:\n%s", fail, r.logs.String())
			}
		})
	}
}

// see SCENARIOS SC-38
func TestScopeCompanionReadsSC38(t *testing.T) {
	withList := func(cfg config.Config) config.Config {
		cfg.Projects[0].Gate.OwnerPathsFile = ownerList
		return cfg
	}
	list := func(body string, err error) func(*mergeRig, *fakeClashes) {
		return func(r *mergeRig, _ *fakeClashes) {
			r.branches = &baseBranchWork{fakeBranchWork: r.bw, body: body, err: err}
		}
	}
	refused := []struct {
		name string
		cfg  config.Config
		edit func(*mergeRig, *fakeClashes)
		rule scope.Refusal
	}{
		{"an_unreadable_base_tree", companionConfig(), func(_ *mergeRig, cl *fakeClashes) { cl.baseFail = errBase },
			scope.RefusedUnreadable},
		{"an_unreadable_owner_path_list", withList(companionConfig()), list("", errBase), scope.RefusedUnreadable},
		{"an_invalid_owner_path_list", withList(companionConfig()), list("../x\n", nil), scope.RefusedUnreadable},
		{"no_reader_for_the_owner_path_list", withList(companionConfig()), nil, scope.RefusedUnreadable},
		{"a_companion_on_the_owner_path_list", withList(companionConfig()), list("# guard\napi/\n", nil),
			scope.RefusedOwnerPath},
	}
	for _, tc := range refused {
		t.Run("SC-38_"+tc.name+"_leaves_the_question_open", func(t *testing.T) {
			r, run := companionRig(t, tc.cfg, tc.edit)
			r.askScope(run, []string{companionFile})
			r.checkLeftOpen(tc.rule)
		})
	}
	t.Run("SC-38_an_unrelated_owner_path_list_lets_the_companion_pass", func(t *testing.T) {
		r, run := companionRig(t, withList(companionConfig()), list(gateList, nil))
		r.askScope(run, []string{companionFile})
		r.checkCompanion("scope_companions")
	})
	t.Run("LD-14_the_owner_path_list_is_read_on_the_host_the_task_keeps", func(t *testing.T) {
		var bw *baseBranchWork
		r, run := companionRig(t, withList(companionConfig()), func(r *mergeRig, _ *fakeClashes) {
			bw = &baseBranchWork{fakeBranchWork: r.bw, body: gateList}
			r.branches = bw
		})
		r.sql(`UPDATE tasks SET host = '` + hostNext + `' WHERE id = 'a1'`)
		r.askScope(run, []string{companionFile})
		r.checkCompanion("scope_companions")
		if bw.host != hostNext {
			t.Errorf("list read on %q, want the kept host %q", bw.host, hostNext)
		}
	})

	// reviewed stores a not-ready review of a1's PR whose blocker names companionFile.
	reviewed := func(r *mergeRig) {
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskPR(ctx, "a1", prNumber); err != nil {
				return err
			}
			task, err := tx.Task(ctx, "a1")
			if err != nil {
				return err
			}
			b := model.Blocker{ID: "b1", Class: model.BlockerMustFix, Summary: "the schema lacks the key",
				Evidence: companionFile + ":1", Acceptance: "the key is there", Status: model.BlockerOpen, Head: headFirst}
			if _, err := tx.SaveBlockers(ctx, task, prNumber, []model.Blocker{b}, nil, model.BlockerProgress{Rounds: 1}); err != nil {
				return err
			}
			_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventReviewResult, Project: projAlpha, TaskID: "a1",
				Attrs: model.Attrs{model.AttrVerdict: string(model.ReviewNotReady), model.AttrHead: b.Head}})
			return err
		})
	}
	t.Run("SC-38_a_file_a_blocker_of_the_task's_PR_names_passes_without_a_config_rule", func(t *testing.T) {
		r, run := companionRig(t, widenConfig(), nil)
		reviewed(r)
		r.askScope(run, []string{companionFile})
		r.checkCompanion(scope.CompanionReviewBlocker)
	})
	t.Run("SC-38_an_unreadable_review_result_leaves_the_question_open", func(t *testing.T) {
		r, run := companionRig(t, widenConfig(), nil)
		reviewed(r)
		r.sql(`UPDATE blocker_ledgers SET ledger = '{'`)
		r.askScope(run, []string{companionFile})
		r.checkLeftOpen(scope.RefusedUnreadable)
	})
}

// see SCENARIOS SC-38
func TestGitBaseFileSC38(t *testing.T) {
	p := testConfig().Projects[0]
	argv := []string{gitBin, "-C", p.Path, "show", "origin/" + p.Base + ":" + ownerList}
	t.Run("SC-38_the_list_is_read_from_the_base_branch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(argv, testutil.Reply{Stdout: gateList})
		got, err := GitBranchWork{Runner: r}.BaseFile(t.Context(), p, ownerList)
		if err != nil || string(got) != gateList {
			t.Errorf("BaseFile = %q, %v; want the list", got, err)
		}
	})
	t.Run("SC-38_a_git_failure_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(argv, testutil.Reply{Err: errBase})
		if _, err := (GitBranchWork{Runner: r}).BaseFile(t.Context(), p, ownerList); !errors.Is(err, errBase) {
			t.Errorf("BaseFile = %v, want %v", err, errBase)
		}
	})
}

// see SCENARIOS SC-37
func TestCompanionStoreErrorsSC37(t *testing.T) {
	clk := clock.NewManual(epoch)
	s := loopSched(t, closedStore(t, clk), clk)
	p, run := s.d.Config.Projects[0], model.Run{ID: RunID("a1", 1), TaskID: "a1"}
	w := widening{files: []string{companionFile}, done: func(context.Context, scope.Refusal) error { return nil }}
	t.Run("SC-37_an_unreadable_store_is_an_error_not_a_refusal", func(t *testing.T) {
		if err := s.weighCompanions(t.Context(), p, run, w, &scope.CompanionFacts{}, nil, nil); err == nil {
			t.Error("weighCompanions = nil, want the store's error")
		}
		if _, err := s.widenTx(t.Context(), p, run, w, &scope.CompanionFacts{}, nil); err == nil {
			t.Error("widenTx = nil, want the store's error")
		}
	})
}

// see SCENARIOS SC-37
func TestWidenGoneSC37(t *testing.T) {
	run := model.Run{ID: RunID("a1", 1), TaskID: "a1", Number: 1, State: model.RunWorking}
	question := func(id string) model.OwnerQuestion {
		return model.OwnerQuestion{ID: id, TaskID: "a1", RunID: run.ID, Project: projAlpha, Kind: model.QuestionScope,
			Cause: model.StopOther, Question: "alpha: widen?", Options: scopeOptions(),
			WidenPaths: []string{companionFile}}
	}
	asked := question("q1")
	end := func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, run.ID, model.RunFailed, "seeded")
	}
	ask := func(id string) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, question(id))
			return err
		}
	}
	cases := []struct {
		name string
		seed func(context.Context, *store.Tx) error
		q    *model.OwnerQuestion
		want bool
	}{
		{"a_live_run_without_a_question_goes_on", nil, nil, false},
		{"an_ended_run_drops_it", end, nil, true},
		{"the_same_open_question_goes_on", ask("q1"), &asked, false},
		{"no_open_question_drops_it", nil, &asked, true},
		{"another_open_question_drops_it", ask("q2"), &asked, true},
	}
	for _, tc := range cases {
		t.Run("SC-37_"+tc.name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.addTask(ownerTask("a1"))
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateRun(ctx, run); err != nil || tc.seed == nil {
					return err
				}
				return tc.seed(ctx, tx)
			})
			got, err := loopSched(t, h.st, h.clk).widenGone(t.Context(), run, tc.q)
			if err != nil || got != tc.want {
				t.Errorf("widenGone = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}
