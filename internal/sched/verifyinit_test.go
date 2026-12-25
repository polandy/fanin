package sched

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/skills"
)

var errProvision = errors.New("read-only file system")

// fakeSkills records each provision as "<worktree> <names>"; err fails it.
type fakeSkills struct {
	mu  sync.Mutex
	got []string
	err error
}

func (f *fakeSkills) Provision(_ context.Context, worktree string, names ...string) (string, error) {
	offLoop("Skills.Provision")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, worktree+" "+strings.Join(names, ","))
	if f.err != nil {
		return "", f.err
	}
	return worktree + "-skills", nil
}

func (f *fakeSkills) provisioned() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.got...)
}

// fakeLegacy records each cleanup's worktree; err fails it.
type fakeLegacy struct {
	mu  sync.Mutex
	got []string
	err error
}

func (f *fakeLegacy) RemoveLegacy(_ context.Context, _ *slog.Logger, worktree string) error {
	offLoop("Legacy.RemoveLegacy")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, worktree)
	return f.err
}

func TestLegacySkillCleanup(t *testing.T) {
	parallel(t)
	for name, err := range map[string]error{
		"VF-58_a_resumed_run_has_its_legacy_skill_copies_removed_before_the_start": nil,
		"VF-58_a_failed_cleanup_does_not_stop_the_run":                             errors.New("boom"),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			f := &fakeLegacy{err: err}
			h.legacy = f
			h.start()
			h.addTask(ownerTask("a1"))
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			spec := h.startSpec(AgentName("a1", 1))
			f.mu.Lock()
			defer f.mu.Unlock()
			if diff := cmp.Diff([]string{spec.Worktree}, f.got); diff != "" {
				t.Errorf("cleaned (-want +got):\n%s", diff)
			}
		})
	}
}

func verifyInitTask(id model.TaskID) model.Task {
	t := ownerTask(id)
	t.Labels = []string{model.LabelVerifyInit}
	return t
}

func TestVerifyInitProvisioning(t *testing.T) {
	parallel(t)
	t.Run("VF-24_VF-53_the_setup_run_gets_the_skills_in_its_worktree_before_the_start", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.skills = &fakeSkills{}
		h.start()
		h.addTask(verifyInitTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		spec := h.startSpec(AgentName("a1", 1))
		want := []string{spec.Worktree + " " + skills.CreateVerify + "," + skills.CreateFormalVerification}
		if diff := cmp.Diff(want, h.skills.(*fakeSkills).provisioned()); diff != "" {
			t.Errorf("provisioned (-want +got):\n%s", diff)
		}
		if spec.SkillDir != spec.Worktree+"-skills" {
			t.Errorf("SkillDir = %q, want the directory beside %q", spec.SkillDir, spec.Worktree)
		}
	})

	t.Run("VF-27_a_maintain_run_gets_the_maintain_skill", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.skills = &fakeSkills{}
		h.start()
		task := ownerTask("a1")
		task.Labels = []string{model.LabelVerifyMaintain}
		h.addTask(task)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		spec := h.startSpec(AgentName("a1", 1))
		want := []string{spec.Worktree + " " + skills.MaintainVerify}
		if diff := cmp.Diff(want, h.skills.(*fakeSkills).provisioned()); diff != "" {
			t.Errorf("provisioned (-want +got):\n%s", diff)
		}
	})

	t.Run("VF-24_an_ordinary_task_gets_no_skill", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.skills = &fakeSkills{}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.skills.(*fakeSkills).provisioned(); len(got) != 0 {
			t.Errorf("provisioned = %v, want none", got)
		}
	})

	t.Run("VF-24_a_failed_provision_fails_the_spawn_before_any_start", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.skills = &fakeSkills{err: errProvision}
		h.start()
		h.addTask(verifyInitTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.events("a1", model.EventTaskState); !strings.Contains(got[len(got)-1], errProvision.Error()) {
			t.Errorf("task detail = %q, want the provision error", got[len(got)-1])
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})

	t.Run("VF-24_no_provisioner_fails_a_setup_run_closed", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(verifyInitTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.events("a1", model.EventTaskState); !strings.Contains(got[len(got)-1], ErrNoSkills.Error()) {
			t.Errorf("task detail = %q, want %v", got[len(got)-1], ErrNoSkills)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
}
