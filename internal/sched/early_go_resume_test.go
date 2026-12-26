package sched

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// noFindingGo is the go_ended reason of an early go whose head turned out to have an owner finding.
const noFindingGo = "it was given before the head was ready for the go, so it covers no owner finding"

// findingOnce is a gate whose first read of the PR's files and patches alone finds a loosened guard.
type findingOnce struct {
	*fakeGates
	files, patches atomic.Bool
}

func (g *findingOnce) For(ctx context.Context, p config.Project, pr int) (gate.Reader, gate.Target, error) {
	_, target, err := g.fakeGates.For(ctx, p, pr)
	return onceGuarded{fakeForge: g.forge, g: g}, target, err
}

// onceGuarded answers the loosened guard once and its forge's own diff after that.
type onceGuarded struct {
	*fakeForge
	g *findingOnce
}

func (f onceGuarded) Files(ctx context.Context, repo string, pr int) ([]string, error) {
	if !f.g.files.Swap(true) {
		return []string{guardedMakefile}, nil
	}
	return f.fakeForge.Files(ctx, repo, pr)
}

func (f onceGuarded) Patches(ctx context.Context, repo string, pr int) ([]forge.FilePatch, error) {
	if !f.g.patches.Swap(true) {
		return []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}, nil
	}
	return f.fakeForge.Patches(ctx, repo, pr)
}

// see SCENARIOS MG-54
func TestEarlyGoEndsOnAFindingOfItsReGate(t *testing.T) {
	parallel(t)
	t.Run("MG-54_a_finding_only_the_re-gate_of_the_go_reads_ends_it_and_the_next_green_asks", func(t *testing.T) {
		r := earlyGoRig(t, false)
		gates := &findingOnce{fakeGates: &fakeGates{forge: r.f, guard: []string{guardedMakefile}}}
		r.onLoop(func(context.Context) { r.s.d.Gates = gates })
		r.f.answer(greenPR())
		r.approveGo()
		r.until(func() bool { return r.lastVerdict("a1").Ready || r.task("a1").State == model.TaskDone })
		r.noBackground()
		if !gates.files.Load() || !gates.patches.Load() {
			t.Fatal("the gate read no finding, want one in the re-gate of the go")
		}
		r.noMerge()
		r.endedEarly(noFindingGo)
		r.approveGo()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges after the new go (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-55
func TestGoAfterAResumeCoversNothingOfTheOldVerdict(t *testing.T) {
	parallel(t)
	t.Run("MG-55_a_go_after_a_resume_is_no_go_on_the_ready_verdict_from_before_it", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		cfg.Projects[0].Merge.Policy = config.MergePolicyGo
		r := prRig(t, cfg)
		svc := r.withOwner()
		r.f.files = []string{codeFile}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		r.readyPR()
		r.until(func() bool { return r.lastVerdict("a1").Ready })
		r.noBackground()
		r.f.answer(pendingPR())
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "stuck")
		})
		if err := svc.ResumeTask(t.Context(), "a1", ""); err != nil {
			t.Fatal(err)
		}
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		r.report(r.run(RunID("a1", 2)), donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok && r.taskIn("a1", model.TaskGating)() })
		r.noBackground()
		// The owner finding is new since the old verdict.
		r.f.mu.Lock()
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		r.f.mu.Unlock()
		c, err := r.owner().RequestGo(t.Context(), "a1", model.ConfirmAsk{Origin: model.ConfirmOriginWeb})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.owner().Approve(t.Context(), c.ID, model.ConfirmByToken); !errors.Is(err, owner.ErrConfirmSession) {
			t.Errorf("Approve by the bare token = %v, want ErrConfirmSession: the ready verdict is from before the resume", err)
		}
		if err := r.owner().Approve(t.Context(), c.ID, model.ConfirmBySession); err != nil {
			t.Fatal(err)
		}
		r.quiet()
		r.noBackground()
		verdicts := len(r.events("a1", model.EventGateVerdict))
		r.f.answer(greenPR())
		r.readAgain()
		r.until(func() bool {
			return len(r.events("a1", model.EventGateVerdict)) > verdicts || r.task("a1").State == model.TaskDone
		})
		r.noBackground()
		r.noMerge()
		r.endedEarly(noFindingGo)
		if n := len(r.gatedQuestions()); n != 1 {
			t.Errorf("open gated questions = %d, want the one for the finding", n)
		}
		r.approveGo()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges after the go on the new ready verdict (-want +got):\n%s", diff)
		}
	})
}
