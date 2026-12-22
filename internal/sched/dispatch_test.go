package sched

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
	"github.com/polandy/fanin/pkg/faninmcp"
	"time"
)

const (
	pickedTodo = "next todo"
	mainRed    = "main red"
)

func ownerTask(id model.TaskID) model.Task {
	return model.Task{ID: id, Title: "owner " + string(id), Prompt: "do " + string(id), OwnerTask: true}
}

func (h *harness) events(id model.TaskID, typ model.EventType) []string {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type != typ {
			continue
		}
		if typ != model.EventGateVerdict {
			out = append(out, ev.Detail)
			continue
		}
		v, err := model.GateVerdictOf(ev)
		if err != nil {
			h.t.Fatalf("gate verdict %q: %v", ev.Detail, err)
		}
		out = append(out, v.Line())
	}
	return out
}

func TestDispatch(t *testing.T) {
	t.Run("PK-3_picker_nothing_ends_idle_and_starts_no_worker", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Idle: true, Reason: textNoTodo}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.taskIn("a1", model.TaskDone))
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("runs = %v, want none", runs)
		}
		if got := h.events("a1", model.EventTaskState); !strings.HasPrefix(got[len(got)-1], IdleDetail) {
			t.Errorf("last task_state = %q, want the %q detail", got[len(got)-1], IdleDetail)
		}
		if !strings.Contains(h.logs.String(), "picker found nothing") {
			t.Errorf("logs lack the idle line:\n%s", h.logs)
		}
	})

	t.Run("RL-1_picker_request_carries_the_projects_picker_role_model", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Roles.Picker.Model = modelOpus
		h := newHarness(t, cfg)
		h.pk.res = pick.Result{Idle: true, Reason: textNoTodo}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.taskIn("a1", model.TaskDone))
		h.pk.mu.Lock()
		defer h.pk.mu.Unlock()
		if len(h.pk.reqs) != 1 || h.pk.reqs[0].Model != modelOpus {
			t.Errorf("picker requests = %+v, want one with model %q", h.pk.reqs, modelOpus)
		}
	})

	t.Run("PK-8_picker_usage_is_recorded_as_token_usage", func(t *testing.T) {
		usage := headless.Usage{Input: 10, Output: 5, CacheRead: 100}
		for _, tc := range []struct {
			name string
			res  pick.Result
			done func(h *harness) func() bool
		}{
			{"idle", pick.Result{Idle: true, Reason: textNoTodo, Usage: usage},
				func(h *harness) func() bool { return h.taskIn("a1", model.TaskDone) }},
			{"pick", pick.Result{Task: "x", Model: pick.ModelSonnet, Usage: usage},
				func(h *harness) func() bool { return h.runIn(RunID("a1", 1), model.RunWorking) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newHarness(t, testConfig())
				h.pk.res = tc.res
				h.start()
				h.addTask(model.Task{ID: "a1", Title: titleLoop})
				h.until(tc.done(h))
				want := []model.TelemetryUsage{{Label: "pick", Model: model.UnknownModel, Input: 10, Output: 5, CacheRead: 100}}
				if diff := cmp.Diff(want, h.usage("a1")); diff != "" {
					t.Errorf("token_usage telemetry (-want +got):\n%s", diff)
				}
			})
		}
	})

	t.Run("SP-7_owner_task_gets_the_explicit_worker_variant_and_a_continued_one_its_branch_and_pr", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			task  model.Task
			facts prompt.Facts
		}{
			{"explicit", ownerTask("a1"), prompt.Facts{Explicit: true}},
			{"continued", model.Task{ID: "a1", Title: titleLoop, Prompt: promptA1, OwnerTask: true, Branch: "fix/a1-x", PR: 9},
				prompt.Facts{Explicit: true, Continue: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newHarness(t, testConfig())
				h.start()
				h.addTask(tc.task)
				h.until(h.runIn(RunID("a1", 1), model.RunWorking))
				tree := worktree.For(alphaProject(t, h.cfg), "a1", false, tc.task.Prompt)
				branch := tree.Branch
				if tc.task.Branch != "" {
					branch = tc.task.Branch
				}
				want, err := prompt.RenderWorker(tc.facts, prompt.Vars{Repo: pathAlpha, Base: baseMain, Hint: tc.task.Prompt,
					Worktree: tree.Path, Branch: branch, PR: tc.task.PR, NonRoutine: faninmcp.NonRoutineText()})
				if err != nil {
					t.Fatal(err)
				}
				if diff := cmp.Diff(want, h.rt.starts()[0].Prompt); diff != "" {
					t.Errorf("prompt (-want +got):\n%s", diff)
				}
			})
		}
	})

	t.Run("PK-8_no_usage_records_no_event", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Idle: true, Reason: textNoTodo}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.taskIn("a1", model.TaskDone))
		if got := h.usage("a1"); len(got) != 0 {
			t.Errorf("token_usage telemetry = %+v, want none", got)
		}
	})

	t.Run("PK-4_failed_pick_spawns_a_worker_that_chooses_its_own_task", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.err = errors.New("ERROR: junk")
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		tree := worktree.For(alphaProject(t, h.cfg), "a1", false, titleLoop)
		want, err := prompt.Render(prompt.Worker, prompt.Vars{Repo: pathAlpha, Base: baseMain, Worktree: tree.Path,
			Branch: tree.Branch, NonRoutine: faninmcp.NonRoutineText()})
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, h.rt.starts()[0].Prompt); diff != "" {
			t.Errorf("prompt (-want +got):\n%s", diff)
		}
		if !strings.Contains(h.logs.String(), "pick failed") {
			t.Errorf("logs lack the pick failed line:\n%s", h.logs)
		}
	})

	t.Run("PK-11_fallback_pick_is_counted_as_an_event_and_still_spawns", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Task: flakyTask, Model: modelOpus, Fallback: true}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.events("a1", model.EventPickFallback); len(got) != 1 {
			t.Errorf("pick_fallback events = %v, want one", got)
		}
	})

	t.Run("PK-11_a_pick_by_the_todo_parser_records_no_fallback", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Task: flakyTask}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.events("a1", model.EventPickFallback); len(got) != 0 {
			t.Errorf("pick_fallback events = %v, want none", got)
		}
	})

	t.Run("PK-5_model_precedence_owner_project_picker", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			task         model.Task
			projectModel string
			picked       string
			want         string
		}{
			{name: "owner wins", task: model.Task{OwnerModel: modelOpus, ProjectModel: modelHaiku}, picked: modelSonnet,
				want: modelOpus},
			{name: "task project model next", task: model.Task{ProjectModel: modelHaiku}, picked: modelOpus, want: modelHaiku},
			{name: "project config model next", projectModel: modelHaiku, picked: modelOpus, want: modelHaiku},
			{name: "picked last", picked: modelOpus, want: modelOpus},
			{name: "kind default without any", want: modelSonnet},
			{name: "opencode gets no model", task: model.Task{WorkerKind: kindOC, OwnerModel: modelOpus}, picked: modelOpus},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfg := testConfig()
				cfg.Projects[0].Model = tc.projectModel
				h := newHarness(t, cfg)
				h.pk.res = pick.Result{Task: flakyTask, Model: tc.picked}
				h.start()
				task := tc.task
				task.ID, task.Title = "a1", "loop"
				h.addTask(task)
				h.until(h.runIn(RunID("a1", 1), model.RunWorking))
				spec := h.rt.starts()[0]
				if filepath.Base(spec.Settings) != SettingsName ||
					filepath.Dir(spec.Settings) != filepath.Dir(spec.MCPConfig) {
					t.Errorf("AW-14: settings = %q, want %s beside the MCP config %q", spec.Settings, SettingsName,
						spec.MCPConfig)
				}
				if spec.Model != tc.want {
					t.Errorf("model = %q, want %q", spec.Model, tc.want)
				}
				if !strings.Contains(spec.Prompt, flakyTask) {
					t.Errorf("prompt lacks the picked task:\n%s", spec.Prompt)
				}
			})
		}
	})

	t.Run("PK-6_owner_task_runs_no_picker_and_takes_no_next_todo", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		id := RunID("a1", 1)
		h.until(h.runIn(id, model.RunWorking))
		if got := h.rt.starts()[0].Prompt; !strings.Contains(got, "do a1") {
			t.Errorf("prompt lacks the owner's task:\n%s", got)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, id, model.Result{Kind: model.ResultDonePR, PR: 7})
		})
		h.until(h.taskIn("a1", model.TaskGating))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, id, model.RunSucceeded, "merged"); err != nil {
				return err
			}
			for _, to := range []model.TaskState{model.TaskPostMerge, model.TaskDone} {
				if err := tx.SetTaskState(ctx, "a1", to, "merged"); err != nil {
					return err
				}
			}
			return nil
		})
		h.until(func() bool { return len(h.timers("a1")) == 0 })
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 1 {
			t.Errorf("runs = %d, want the one run", len(runs))
		}
		if n := h.pk.calls(); n != 0 {
			t.Errorf("picker calls = %d, want none", n)
		}
	})

	// see SCENARIOS LN-1, LN-4
	t.Run("LN-1_LN-4_any_task_kind_takes_the_lowest_free_slot", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Task: pickedTodo}
		h.start()
		h.addTask(ownerTask("a1"))
		h.addTask(model.Task{ID: "a2", Title: "analyze", Shape: model.ShapeAnalysis, OwnerTask: true, Prompt: "why"})
		h.addTask(model.Task{ID: "a3", Title: "oc", WorkerKind: kindOC})
		h.until(func() bool {
			return h.runIn(RunID("a1", 1), model.RunWorking)() && h.runIn(RunID("a2", 1), model.RunWorking)()
		})
		h.quiet()
		if runs := h.runs("a3"); len(runs) != 0 || h.task("a3").State != model.TaskQueued {
			t.Fatalf("a3 = %s with %d runs, want queued without a slot", h.task("a3").State, len(runs))
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, RunID("a1", 1), model.RunCanceled, "owner"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "owner")
		})
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		got := map[model.TaskID]int{}
		for _, id := range []model.TaskID{"a2", "a3"} {
			run := h.runs(id)[0]
			got[id] = run.Slot
			if strings.Contains(run.Worker.Agent, "lane") || run.Worker.Agent != AgentName(id, 1) || run.Branch != "" {
				t.Errorf("run %s: agent %q branch %q, want %q and no lane name", run.ID, run.Worker.Agent, run.Branch,
					AgentName(id, 1))
			}
		}
		if diff := cmp.Diff(map[model.TaskID]int{"a2": 2, "a3": 1}, got); diff != "" {
			t.Errorf("slots (-want +got):\n%s", diff)
		}
		if oc := h.rt.starts()[2]; oc.Model != "" || !strings.Contains(oc.Prompt, pickedTodo) {
			t.Errorf("opencode spec = model %q prompt %q, want no model and the picked task", oc.Model, oc.Prompt)
		}
	})

	// see SCENARIOS LN-2, LN-5
	t.Run("LN-2_LN-5_runs_are_found_by_task_id_in_their_project", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.addTask(model.Task{ID: "b1", Project: projBash, Title: "bash", OwnerTask: true})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("b1"); len(runs) != 0 {
			t.Errorf("bash project runs = %v, want none: fanind leaves loop: bash alone", runs)
		}
		if diff := cmp.Diff([]string{projAlpha}, h.s.Projects()); diff != "" {
			t.Errorf("Projects (-want +got):\n%s", diff)
		}
	})
}

func TestPromptName(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		shape model.Shape
		forge string
		want  prompt.Name
	}{
		{kindOC, model.ShapePR, config.ForgeGitHub, prompt.WorkerOC},
		{kindCC, model.ShapeAnalysis, config.ForgeGitea, prompt.WorkerGiteaAnalyze},
		{kindCC, model.ShapeAnalysis, config.ForgeGitHub, prompt.WorkerAnalyze},
		{kindCC, model.ShapePR, config.ForgeGitea, prompt.WorkerGitea},
		{kindCC, model.ShapePR, config.ForgeGitHub, prompt.Worker},
	} {
		if got := promptName(tc.kind, tc.shape, tc.forge); got != tc.want {
			t.Errorf("promptName(%s, %s, %s) = %s, want %s", tc.kind, tc.shape, tc.forge, got, tc.want)
		}
	}
}

func TestDispatchStops(t *testing.T) {
	t.Run("LN-3_pause_is_consumed_before_the_next_worker_until_resume", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPause(ctx, projAlpha)
			return err
		})
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(func() bool {
			paused, err := h.st.Paused(t.Context(), projAlpha)
			return err == nil && !paused
		})
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 || h.pk.calls() != 0 {
			t.Fatalf("paused project: %d runs, %d picks, want none", len(runs), h.pk.calls())
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.Resume(ctx, projAlpha) })
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})

	t.Run("LN-3_consumed_pause_holds_across_a_scheduler_restart", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPause(ctx, projAlpha)
			return err
		})
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(func() bool {
			paused, err := h.st.Paused(t.Context(), projAlpha)
			return err == nil && !paused
		})
		h.quiet()
		h.restart()
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 || h.pk.calls() != 0 {
			t.Fatalf("restarted paused project: %d runs, %d picks, want none", len(runs), h.pk.calls())
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.Resume(ctx, projAlpha) })
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})

	t.Run("ci_hold_blocks_fresh_workers_but_its_fix_task", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: mainRed, FixTask: "a2"})
			return err
		})
		h.start()
		h.addTask(ownerTask("a1"))
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("held task runs = %v, want none", runs)
		}
	})

	// see SCENARIOS AW-30
	t.Run("AW-30_a_run_waiting_on_the_owner_frees_its_slot", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel = 1
		h := newHarness(t, cfg)
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "main is red"})
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := h.run(run.ID).State; got != model.RunReported {
			t.Fatalf("a1 run = %s, want %s", got, model.RunReported)
		}
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if got := h.runs("a2")[0].Slot; got != 2 {
			t.Errorf("a2 slot = %d, want 2, past the slot a1's open pane keeps", got)
		}
		if h.stopped(run.Worker.Agent)() {
			t.Errorf("a1 pane closed, want it open while it waits on the owner")
		}
	})

	t.Run("MG-8_ci_fix_task_starts_when_every_slot_is_used", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.addTask(ownerTask("a4"))
		h.addTask(ownerTask("a3"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: mainRed, FixTask: "a3"})
			return err
		})
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		h.quiet()
		if got := h.runs("a3")[0].Slot; got != 3 {
			t.Errorf("fix task slot = %d, want 3, one past max_parallel 2", got)
		}
		if runs := h.runs("a4"); len(runs) != 0 {
			t.Errorf("held task runs = %v, want none", runs)
		}
	})

	t.Run("MG-8_unreadable_holds_with_every_slot_used_start_no_task", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.sql(`INSERT INTO holds (id, project, kind, reason, fix_task, created_at, lifted_at)
			VALUES ('h1', '` + projAlpha + `', 'bogus', 'x', 'a3', 0, 0)`)
		h.addTask(ownerTask("a3"))
		h.until(h.logged(stepFailed))
		if runs := h.runs("a3"); len(runs) != 0 {
			t.Errorf("runs = %v, want none on unreadable holds", runs)
		}
	})

	t.Run("WI-5_instructions_end_every_worker_prompt", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Instructions = "Run ci.yml locally."
		h := newHarness(t, cfg)
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.rt.starts()[0].Prompt; !strings.Contains(got, prompt.InstructionsHeading+"\nRun ci.yml locally.\n") {
			t.Errorf("prompt lacks the instructions block:\n%s", got)
		}
	})

	t.Run("QL-4_worker_prompt_names_the_mirror", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Quality = &config.Quality{Mirror: "make ci"}
		h := newHarness(t, cfg)
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.rt.starts()[0].Prompt; !strings.Contains(got, "`make ci`") {
			t.Errorf("prompt does not name the mirror:\n%s", got)
		}
	})

	t.Run("WI-3_missing_instructions_file_fails_the_task", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Path = t.TempDir()
		cfg.Projects[0].InstructionsFile = "docs/none.md"
		h := newHarness(t, cfg)
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.events("a1", model.EventTaskState); !strings.Contains(got[len(got)-1], config.ErrInstructions.Error()) {
			t.Errorf("detail = %q, want %v", got[len(got)-1], config.ErrInstructions)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})

	t.Run("worker_kind_without_herdr_is_refused", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: "hl", OwnerTask: true, WorkerKind: kindHL})
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.events("a1", model.EventTaskState); !strings.Contains(got[len(got)-1], ErrWorkerKind.Error()) {
			t.Errorf("detail = %q, want %v", got[len(got)-1], ErrWorkerKind)
		}
	})

	t.Run("owner_model_the_kind_does_not_take_fails_the_task", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: "bad", OwnerTask: true, OwnerModel: "gpt"})
		h.until(h.taskIn("a1", model.TaskFailed))
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("runs = %v, want none", runs)
		}
	})

	t.Run("SP-8_failed_MCP_config_write_is_a_failed_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.files = failingFiles{}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunFailed))
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
}

type failingFiles struct{}

var errDisk = errors.New("disk full")

func (failingFiles) Prepare(context.Context, config.Project, model.Run, map[string]string) (RunPaths, error) {
	return RunPaths{}, errDisk
}

func (failingFiles) RunDir(run model.RunID) string { return string(run) }

func (failingFiles) RemoveRunDir(string) error { return errDisk }

func (failingFiles) Live() ([]model.RunID, error) { return nil, nil }

func (failingFiles) Closed(model.RunID) error { return errDisk }

var _ runtime.WorkerRuntime = (*fakeRuntime)(nil)

// TestSlotHostSF63 covers SCENARIOS SF-63: a run the scheduler starts carries its host and counts.
func TestSlotHostSF63(t *testing.T) {
	t.Run("SF-63_a_scheduler_started_run_counts_in_the_slot_hours", func(t *testing.T) {
		h := newHarness(t, testConfig())
		if _, err := h.st.RecordCapacity(context.Background(), []model.HostCapacity{
			{Host: config.HostLocal, Slots: 2, Reachable: true}}); err != nil {
			t.Fatal(err)
		}
		h.start()
		run := h.startOwner("a1")
		if run.Worker.Host != config.HostLocal {
			t.Errorf("run host = %q, want %q", run.Worker.Host, config.HostLocal)
		}
		h.advance(time.Minute)
		if _, err := h.st.UpdateStats(t.Context()); err != nil {
			t.Fatal(err)
		}
		rows, err := h.st.SlotHourly(t.Context(), time.Time{}, epoch.Add(24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var peak int
		var busy int64
		for _, r := range rows {
			peak, busy = max(peak, r.Peak), busy+r.Busy
		}
		if peak != 1 || busy == 0 {
			t.Errorf("peak = %d, busy = %d in %+v; want 1 worker with busy time", peak, busy, rows)
		}
	})
}
