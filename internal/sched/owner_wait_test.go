package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// The files and head the owner-wait tests share: a1's PR moves coreOld to coreFile.
const (
	coreFile = "internal/core/core.go"
	coreOld  = "internal/legacy/core.go"
	goHead   = "h1"
	laneCore = "core"
	laneWeb  = "web"
	webPaths = "web/**"
)

// coreHarness is a serial_parallel lanes project with lanes core (the default) and web, two slots and two parked PRs.
func coreHarness(t *testing.T) *harness {
	t.Helper()
	cfg := serialTwoSlots()
	p := &cfg.Projects[0]
	p.SerialParallel = config.SerialParallelLanes
	p.Lanes = []config.Lane{{Name: laneWeb, Paths: []string{webPaths}}, {Name: laneCore}}
	h := newHarness(t, cfg)
	h.prs = &fakeChanges{head: goHead, files: []string{coreFile, coreOld}}
	return h
}

// laneScoped is an owner task of lane with allowed_paths.
func laneScoped(id model.TaskID, lane string, paths ...string) model.Task {
	t := inLane(id, lane)
	t.AllowedPaths = paths
	return t
}

// waitsForGo turns gating task id into one whose ready verdict for goHead has an open gated question.
func (h *harness) waitsForGo(id model.TaskID) {
	h.t.Helper()
	detail, attrs, err := model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: heldPR, Head: goHead,
		Summary: "ready for go"}.Record()
	if err != nil {
		h.t.Fatal(err)
	}
	h.taskEvent(model.Event{Type: model.EventGateVerdict, TaskID: id, Detail: detail, Attrs: attrs})
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{ID: "go-" + string(id), TaskID: id, Project: projAlpha,
			Kind: model.QuestionGated, Cause: model.StopGate, Question: "Project alpha: PR #7 of " + string(id) + " is ready for go.",
			Options: []model.Option{{Label: model.GatedGo}, {Label: "Wait"}}, Head: goHead})
		return err
	})
}

// seedHolder stores task in state with one ended run that reported PR heldPR, as seedOpenPR does.
func (h *harness) seedHolder(task model.Task, state model.TaskState) {
	h.t.Helper()
	h.addTask(task)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		run := RunID(task.ID, 1)
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: task.ID, Number: 1, Slot: 0, Branch: heldBranch,
			Token: "t", Worker: model.Worker{Agent: AgentName(task.ID, 1)}}); err != nil {
			return err
		}
		return tx.SetRunResult(ctx, run, model.Result{Kind: model.ResultDonePR, PR: heldPR, Branch: heldBranch})
	})
	h.sql(`UPDATE tasks SET state = '` + string(state) + `', pr = 7 WHERE id = '` + string(task.ID) + `'`)
	h.sql(`UPDATE runs SET state = 'succeeded' WHERE task_id = '` + string(task.ID) + `'`)
}

// queueText waits until the published queue shows id waiting and returns its waiting text.
func (h *harness) queueText(id model.TaskID) string {
	h.t.Helper()
	var text string
	h.onLoopUntil(func() bool {
		for _, q := range h.s.Queues() {
			for _, e := range q.Entries {
				if e.Task.ID == id && e.Wait != nil {
					text = e.Wait.Text
					return true
				}
			}
		}
		return false
	})
	return text
}

// see SCENARIOS CH-111, CH-112, CH-114
func TestOwnerWaitLanes(t *testing.T) {
	parallel(t)
	t.Run("CH-111_CH-112_a_pr_that_waits_for_the_go_frees_its_lane_and_holds_its_files", func(t *testing.T) {
		h := coreHarness(t)
		h.seedHolder(laneScoped("a1", laneCore, "internal/core/**", "internal/legacy/**"), model.TaskGating)
		h.waitsForGo("a1")
		h.start()
		h.addTask(laneScoped("b1", laneCore, "docs/**"))
		h.mustStart("b1")
		h.addTask(laneScoped("c1", laneCore, "internal/legacy/**"))
		h.until(func() bool { return strings.Contains(h.queueText("c1"), coreOld) })
		if got, want := h.queueText("c1"), model.ReservedBy("a1", coreOld); got != want {
			t.Errorf("c1 waiting = %q, want %q", got, want)
		}
		h.assertQueued("c1")
		if got := h.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want it still gating for its go", got)
		}

		h.restart()
		h.merge("b1")
		h.addTask(laneScoped("d1", laneCore, "cmd/**"))
		h.mustStart("d1")
		if got := h.queueText("c1"); !strings.HasPrefix(got, "waits on a1: it waits for the owner and holds ") {
			t.Errorf("c1 waiting after the restart = %q, want it behind a1's reservation", got)
		}
		h.assertQueued("c1")
	})
}

// see SCENARIOS CH-111
func TestOwnerWaitPlaces(t *testing.T) {
	parallel(t)
	t.Run("CH-111_optimistic_a_holder_paused_on_the_owner_frees_its_place", func(t *testing.T) {
		cfg := serialTwoSlots()
		cfg.Projects[0].SerialParallel = config.SerialParallelOptimistic
		h := newHarness(t, cfg)
		h.seedHolder(withPaths("a1", "internal/core/**"), model.TaskPaused)
		h.addTask(withPaths("a2", webPaths))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.addTask(withPaths("a3", "docs/**"))
		h.mustStart("a3")
		h.restart()
		h.addTask(withPaths("a4", "cmd/**"))
		h.quiet()
		h.quiet()
		h.assertStarted("a3")
		if got := h.queueText("a4"); got != "waits on a2: serial project, 2 tasks hold it, max_parallel reached" {
			t.Errorf("a4 waiting = %q, want it behind the two running holders", got)
		}
	})

	t.Run("CH-111_a_fix_lane_full_of_prs_that_wait_for_the_go_starts_a_new_fix_task", func(t *testing.T) {
		cfg := serialTwoSlots()
		p := &cfg.Projects[0]
		p.SerialParallel, p.FixLaneSlots = config.SerialParallelOptimistic, 2
		h := newHarness(t, cfg)
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.stop()
		for _, id := range []model.TaskID{"f1", "f2"} {
			h.sql(`UPDATE runs SET state = 'succeeded' WHERE task_id = '` + string(id) + `'`)
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunResult(ctx, RunID(id, 1), model.Result{Kind: model.ResultDonePR, PR: heldPR})
			})
			h.sql(`UPDATE tasks SET state = 'gating', pr = 7 WHERE id = '` + string(id) + `'`)
			h.waitsForGo(id)
		}
		h.laneTask("f3")
		h.restartWith(func(*fakeRuntime) {})
		h.until(h.runIn(RunID("f3", 1), model.RunWorking))
		for _, id := range []model.TaskID{"f1", "f2"} {
			if got := h.task(id).State; got != model.TaskGating {
				t.Errorf("%s = %s, want it still gating for its go", id, got)
			}
		}
	})
}

// see SCENARIOS CH-116
func TestOwnerWaitOptimisticReservesNothing(t *testing.T) {
	parallel(t)
	t.Run("CH-116_optimistic_tasks_on_the_waiting_prs_files_or_without_paths_start", func(t *testing.T) {
		cfg := serialTwoSlots()
		cfg.Projects[0].SerialParallel = config.SerialParallelOptimistic
		h := newHarness(t, cfg)
		h.prs = &fakeChanges{head: goHead, files: []string{coreFile, coreOld}}
		h.seedHolder(withPaths("a1", "internal/core/**", "internal/legacy/**"), model.TaskGating)
		h.waitsForGo("a1")
		h.start()
		h.addTask(withPaths("b1", "internal/core/**"))
		h.mustStart("b1")
		h.restart()
		h.addTask(ownerTask("c1"))
		h.mustStart("c1")
		if got := h.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want it still gating for its go", got)
		}
	})
}

// see SCENARIOS CH-113
func TestOwnerWaitCap(t *testing.T) {
	parallel(t)
	t.Run("CH-113_at_max_parked_prs_waiting_holders_no_task_starts_and_one_question_names_them", func(t *testing.T) {
		h := coreHarness(t)
		h.withOwner()
		h.seedHolder(laneScoped("a1", laneCore, "internal/core/**"), model.TaskNeedsOwner)
		h.seedHolder(laneScoped("a2", laneWeb, webPaths), model.TaskGating)
		h.waitsForGo("a2")
		h.addTask(laneScoped("b1", laneCore, "docs/**"))
		h.start()
		h.until(func() bool { return len(h.parkedQuestions()) == 1 })
		h.quiet()
		h.quiet()
		qs := h.parkedQuestions()
		if len(qs) != 1 || !strings.Contains(qs[0].Question, "2 tasks wait for you (a1, a2)") ||
			!strings.Contains(qs[0].Question, "max_parked_prs is 2") {
			t.Errorf("parked questions = %+v, want one naming the cap 2, the count 2 and a1, a2", qs)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none at the cap", n)
		}
		h.restart()
		h.quiet()
		h.quiet()
		if qs := h.parkedQuestions(); len(qs) != 1 {
			t.Errorf("parked questions after the restart = %d, want still one", len(qs))
		}
		h.assertQueued("b1")
	})
}

// see SCENARIOS CH-114
func TestOwnerWaitGoInTakenLane(t *testing.T) {
	parallel(t)
	t.Run("CH-114_after_the_go_the_pr_merges_although_another_task_runs_in_its_lane", func(t *testing.T) {
		cfg := mergeConfig()
		p := &cfg.Projects[0]
		p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial = 2, 2, 2, true
		p.SerialParallel = config.SerialParallelLanes
		p.Lanes = []config.Lane{{Name: laneWeb, Paths: []string{webPaths}}, {Name: laneCore}}
		r := prRig(t, cfg)
		r.withOwner()
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		r.readyPR()
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		r.addTask(laneScoped("a2", laneCore, "docs/**"))
		r.mustStart("a2")
		if _, err := r.owner().Answer(r.t.Context(), "a1", "1", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.task("a2").State; got != model.TaskRunning {
			t.Errorf("a2 = %s, want it still running in the lane", got)
		}
		for _, id := range []model.TaskID{"a1", "a2"} {
			for _, kind := range model.AllInvariantKinds {
				if evs := r.invariantEvents(id, kind); len(evs) != 0 {
					t.Errorf("%s invariant events %s = %+v, want none", id, kind, evs)
				}
			}
		}
	})
	t.Run("CH-111_CH-112_CH-114_an_ordinary_pr_ready_for_go_frees_its_lane_and_merges_on_the_go", func(t *testing.T) {
		cfg := mergeConfig()
		p := &cfg.Projects[0]
		p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial = 2, 2, 2, true
		p.SerialParallel, p.Merge.Policy = config.SerialParallelLanes, config.MergePolicyGo
		p.Lanes = []config.Lane{{Name: laneWeb, Paths: []string{webPaths}}, {Name: laneCore}}
		r := prRig(t, cfg)
		r.f.files = []string{codeFile}
		r.gates = &fakeGates{forge: r.f, kind: forge.KindGitHub}
		r.prs = &fakeChanges{head: greenPR().HeadSHA, files: []string{codeFile}}
		r.withOwner()
		r.start()
		r.readyPR()
		r.noMerge()
		if qs := r.gatedQuestions(); len(qs) != 0 {
			t.Fatalf("gated questions = %+v, want none on the ordinary go path", qs)
		}
		r.addTask(laneScoped("a2", laneCore, "docs/**"))
		r.mustStart("a2")
		r.addTask(laneScoped("a3", laneCore, "internal/x/**"))
		r.until(func() bool { return strings.Contains(r.queueText("a3"), codeFile) })
		if got, want := r.queueText("a3"), model.ReservedBy("a1", codeFile); got != want {
			t.Errorf("a3 waiting = %q, want %q", got, want)
		}
		r.assertQueued("a3")
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.task("a2").State; got != model.TaskRunning {
			t.Errorf("a2 = %s, want it still running in the lane", got)
		}
		for _, kind := range model.AllInvariantKinds {
			if evs := r.invariantEvents("a1", kind); len(evs) != 0 {
				t.Errorf("a1 invariant events %s = %+v, want none", kind, evs)
			}
		}
	})
}

// see SCENARIOS CH-110, CH-111
func TestOwnerWaitCarriedGo(t *testing.T) {
	parallel(t)
	t.Run("CH-110_a_pr_whose_go_was_carried_keeps_its_lane_until_the_go_ends", func(t *testing.T) {
		h := coreHarness(t)
		h.seedHolder(laneScoped("a1", laneCore, "internal/core/**"), model.TaskGating)
		h.taskEvent(model.Event{Type: model.EventOwnerGo, TaskID: "a1", Attrs: model.Attrs{model.AttrHead: "h0"}})
		h.taskEvent(model.Event{Type: model.EventGoCarried, TaskID: "a1",
			Attrs: model.Attrs{model.AttrFrom: "h0", model.AttrHead: goHead}})
		detail, attrs, err := model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: heldPR, Head: goHead,
			Summary: "ready on the carried go"}.Record()
		if err != nil {
			t.Fatal(err)
		}
		h.taskEvent(model.Event{Type: model.EventGateVerdict, TaskID: "a1", Detail: detail, Attrs: attrs})
		h.addTask(laneScoped("a2", laneCore, "docs/**"))
		h.addTask(laneScoped("a3", laneWeb, webPaths))
		h.start()
		h.mustStart("a3")
		const busy = "waits on a1: lane core busy"
		if got := h.queueText("a2"); got != busy {
			t.Errorf("a2 waiting = %q, want %q: a1's go stands", got, busy)
		}
		h.restart()
		h.merge("a3")
		h.addTask(laneScoped("a4", laneWeb, webPaths))
		h.mustStart("a4")
		if got := h.queueText("a2"); got != busy {
			t.Errorf("a2 waiting after the restart = %q, want %q", got, busy)
		}
		h.assertQueued("a2")
		h.taskEvent(model.Event{Type: model.EventGoEnded, TaskID: "a1",
			Attrs: model.Attrs{model.AttrFrom: goHead, model.AttrHead: goHead}})
		h.mustStart("a2")
	})
	t.Run("CH-110_a_go_a_resume_dropped_frees_the_lane_of_a_pr_ready_for_go_again", func(t *testing.T) {
		h := coreHarness(t)
		h.seedHolder(laneScoped("a1", laneCore, "internal/core/**"), model.TaskGating)
		h.taskEvent(model.Event{Type: model.EventOwnerGo, TaskID: "a1"})
		h.taskEvent(model.Event{Type: model.EventTaskResumed, TaskID: "a1", Detail: "merge given up, resumed"})
		detail, attrs, err := model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: heldPR, Head: goHead,
			Summary: "ready for a new go"}.Record()
		if err != nil {
			t.Fatal(err)
		}
		h.taskEvent(model.Event{Type: model.EventGateVerdict, TaskID: "a1", Detail: detail, Attrs: attrs})
		h.addTask(laneScoped("a2", laneCore, "docs/**"))
		h.start()
		h.mustStart("a2")
	})
}
