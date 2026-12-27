package sched

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

const (
	kindLeftWeak = "local"
	aliasSmall   = "small"
)

// diagnosisRig is a PR rig whose project allows four fix rounds per run and names an upgrade model.
func diagnosisRig(t *testing.T, upgrade string) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	p := &cfg.Projects[0]
	p.Budgets.FixRoundsPerRun = 4
	p.Budgets.MaxRunsPerTask = 4
	p.ModelRules = config.ModelRules{Upgrade: upgrade}
	r := prRig(t, cfg, redPR())
	r.start()
	return r
}

func TestDiagnosisRun(t *testing.T) {
	parallel(t)
	t.Run("AW-39_the_third_red_starts_one_diagnosis_run_on_the_upgrade_model", func(t *testing.T) {
		r := diagnosisRig(t, modelOpus)
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.redRound(run, 2)
		r.reportEdited(run)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		spec := r.startSpec(AgentName("a1", 2))
		if spec.Model != modelOpus {
			t.Errorf("diagnosis run model = %q, want %q", spec.Model, modelOpus)
		}
		if !strings.Contains(spec.Prompt, "root cause") {
			t.Errorf("diagnosis run prompt lacks the diagnosis instruction:\n%s", spec.Prompt)
		}
		want := []string{string(prompt.NudgeFix), string(prompt.NudgeFix), DiagnosisDetail}
		if diff := cmp.Diff(want, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		if got := r.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("run 1 state = %s, want %s", got, model.RunRolledOver)
		}
	})

	t.Run("AW-39_only_one_diagnosis_run_per_task", func(t *testing.T) {
		r := diagnosisRig(t, modelOpus)
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.redRound(run, 2)
		r.reportEdited(run)
		next := RunID("a1", 2)
		r.until(r.runIn(next, model.RunWorking))
		run = r.run(next)
		r.f.answer(causePR("TestOther", 9))
		for i := 1; i <= 4; i++ {
			r.redRound(run, i)
		}
		r.reportEdited(run)
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
		if got := r.startSpec(AgentName("a1", 3)).Model; got != modelSonnet {
			t.Errorf("run 3 model = %q, want the task's own %q", got, modelSonnet)
		}
		n := 0
		for _, d := range r.events("a1", model.EventWorkerNudged) {
			if d == DiagnosisDetail {
				n++
			}
		}
		if n != 1 {
			t.Errorf("diagnosis runs = %d, want 1", n)
		}
	})

	t.Run("AW-39_without_an_upgrade_model_the_third_red_is_a_fix_nudge", func(t *testing.T) {
		r := diagnosisRig(t, "")
		run := r.startPR("a1", "")
		for i := 1; i <= 3; i++ {
			r.redRound(run, i)
		}
		if slices.Contains(r.events("a1", model.EventWorkerNudged), DiagnosisDetail) {
			t.Error("a diagnosis run started without an upgrade model")
		}
		if runs := r.runs("a1"); len(runs) != 1 {
			t.Errorf("runs = %d, want the one run", len(runs))
		}
	})

	t.Run("AW-39_a_task_that_left_a_weak_project_kind_has_no_upgrade_run", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.WorkerKinds[kindLeftWeak] = config.WorkerKind{Runtime: config.RuntimeHerdr, Models: []string{aliasSmall},
			DefaultModel: aliasSmall, Weak: new(true)}
		p := &cfg.Projects[0]
		p.Budgets.FixRoundsPerRun = 4
		p.Budgets.MaxRunsPerTask = 4
		p.WorkerKind = kindLeftWeak
		p.ModelRules = config.ModelRules{Upgrade: aliasSmall}
		r := prRig(t, cfg, redPR())
		r.start()
		run := r.startPR("a1", config.DefaultWorkerKind)
		for i := 1; i <= 3; i++ {
			r.redRound(run, i)
		}
		if slices.Contains(r.events("a1", model.EventWorkerNudged), DiagnosisDetail) {
			t.Error("a diagnosis run started on the model the task already runs")
		}
		task := r.task("a1")
		set, _ := cfg.Project(p.Name)
		if r.s.canUpgrade(set, task) {
			t.Error("canUpgrade = true; the weak kind's upgrade model does not apply")
		}
	})

	t.Run("AW-39_a_task_that_left_a_weak_project_kind_takes_an_upgrade_model_its_kind_has", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.WorkerKinds[kindLeftWeak] = config.WorkerKind{Runtime: config.RuntimeHerdr, Models: []string{aliasSmall},
			DefaultModel: aliasSmall, Weak: new(true)}
		p := &cfg.Projects[0]
		p.WorkerKind = kindLeftWeak
		p.ModelRules = config.ModelRules{Upgrade: cfg.WorkerKinds[config.DefaultWorkerKind].Models[0]}
		r := prRig(t, cfg, redPR())
		r.start()
		r.startPR("a1", config.DefaultWorkerKind)
		set, _ := cfg.Project(p.Name)
		task := r.task("a1")
		task.ChosenModel = ""
		if !r.s.canUpgrade(set, task) {
			t.Error("canUpgrade = false; the task's kind has the upgrade model")
		}
	})

	t.Run("AW-39_no_diagnosis_run_when_the_task_has_no_run_left", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Budgets.FixRoundsPerRun = 4
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		cfg.Projects[0].ModelRules = config.ModelRules{Upgrade: modelOpus}
		r := prRig(t, cfg, redPR())
		r.start()
		run := r.startPR("a1", "")
		for i := 1; i <= 3; i++ {
			r.redRound(run, i)
		}
		if slices.Contains(r.events("a1", model.EventWorkerNudged), DiagnosisDetail) {
			t.Error("a diagnosis run started past max_runs_per_task")
		}
	})
}
