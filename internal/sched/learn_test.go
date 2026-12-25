package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

const memoryRule = "Wrap errors with %w."

// memoryConfig turns the lessons checklist and the lessons memory of the first project on.
func memoryConfig(cfg config.Config) config.Config {
	cfg = lessonsConfig(cfg)
	cfg.Projects[0].Lessons.MemoryChars = 1500
	return cfg
}

// lessonsPR is a green PR whose body carries a Lessons section of one entry.
func lessonsPR() forge.PR {
	pr := greenPR()
	pr.Body = "Fixes it.\n\n## Lessons\n\n- cause: lint\n  rule: " + memoryRule + "\n  why: errorlint flags %v.\n" +
		"  check: golangci-lint run\n"
	return pr
}

func (h *harness) seedMemory(project string) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AddLearnEntry(ctx, model.LearnEntry{Project: project, Cause: model.RedLint, Rule: memoryRule,
			TaskID: "z0", PR: 7})
		return err
	})
}

func (h *harness) memoryOf(project string) []model.LearnEntry {
	h.t.Helper()
	list, err := h.st.LearnEntries(context.Background(), project)
	if err != nil {
		h.t.Fatal(err)
	}
	return list
}

// TestLearnOnMerge stores the Lessons of a merged PR and merges a PR without them unchanged (SCENARIOS RC-8, RC-12).
func TestLearnOnMerge(t *testing.T) {
	parallel(t)
	t.Run("RC-8_a_merged_PR_leaves_its_lessons_with_provenance", func(t *testing.T) {
		r := prRig(t, memoryConfig(mergeConfig()), lessonsPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		got := r.memoryOf(projAlpha)
		if len(got) != 1 || got[0].Rule != memoryRule || got[0].TaskID != "a1" || got[0].PR != prNumber ||
			got[0].Hits != 1 || got[0].MergedAt.IsZero() {
			t.Errorf("memory = %+v, want the PR's lesson from a1 #%d", got, prNumber)
		}
	})
	t.Run("RC-12_a_PR_without_the_section_merges_unchanged", func(t *testing.T) {
		r := prRig(t, memoryConfig(mergeConfig()))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if got := r.memoryOf(projAlpha); len(got) != 0 {
			t.Errorf("memory = %+v, want none", got)
		}
	})
	t.Run("RC-11_memory_off_learns_nothing", func(t *testing.T) {
		r := prRig(t, mergeConfig(), lessonsPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.memoryOf(projAlpha); len(got) != 0 {
			t.Errorf("memory = %+v, want none with memory_chars 0", got)
		}
	})
}

// TestMemoryInPrompts renders the lessons memory after the red-cause checklist of new PR workers and fix nudges
// (SCENARIOS RC-12).
func TestMemoryInPrompts(t *testing.T) {
	parallel(t)
	t.Run("RC-12_the_worker_prompt_carries_the_memory_after_the_checklist", func(t *testing.T) {
		h := newHarness(t, memoryConfig(testConfig()))
		h.appendEvents(redVerdictOf(projAlpha, "z1", model.RedLint))
		h.seedMemory(projAlpha)
		h.seedMemory(projBash)
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		got := h.rt.starts()[0].Prompt
		red, mem := strings.Index(got, prompt.LessonsHeading), strings.Index(got, learn.Heading)
		if red < 0 || mem < red || strings.Count(got, memoryRule) != 1 || !strings.Contains(got, learn.Advice) {
			t.Errorf("prompt lacks the memory of its own project after the checklist:\n%s", got)
		}
	})
	t.Run("RC-12_the_fix_nudge_carries_the_memory", func(t *testing.T) {
		r := prRig(t, memoryConfig(mergeConfig()), redPR())
		r.seedMemory(projAlpha)
		r.start()
		run := r.startPR("a1", "")
		if text := r.redRound(run, 1); !strings.Contains(text, learn.Heading) || !strings.Contains(text, memoryRule) {
			t.Errorf("fix nudge lacks the memory:\n%s", text)
		}
	})
	t.Run("RC-12_an_unreadable_store_gives_no_memory", func(t *testing.T) {
		h := newHarness(t, memoryConfig(testConfig()))
		h.seedMemory(projAlpha)
		h.start()
		got, ran := "x", false
		h.onLoop(func(ctx context.Context) {
			dead, cancel := context.WithCancel(ctx)
			cancel()
			got, ran = h.s.memory(dead, h.s.projects[0]), true
		})
		if !ran || got != "" {
			t.Errorf("memory on an unreadable store = %q (ran %v), want none", got, ran)
		}
	})
}

// TestLearnFromFailurePaths: an unreadable PR or store learns nothing and never fails the merge (SCENARIOS RC-8).
func TestLearnFromFailurePaths(t *testing.T) {
	parallel(t)
	t.Run("RC-8_an_unreadable_PR_learns_nothing", func(t *testing.T) {
		r := prRig(t, memoryConfig(mergeConfig()))
		r.f.prs, r.f.errs = []forge.PR{{}}, []error{forge.ErrNotFound}
		r.start()
		r.s.learnFrom(context.Background(), mergeJob{p: r.s.projects[0], run: model.Run{TaskID: "a1"}, pr: prNumber})
		if got := r.memoryOf(projAlpha); len(got) != 0 {
			t.Errorf("memory = %+v, want none", got)
		}
	})
	t.Run("RC-8_an_unwritable_store_learns_nothing", func(t *testing.T) {
		r := prRig(t, memoryConfig(mergeConfig()), lessonsPR())
		r.start()
		dead, cancel := context.WithCancel(context.Background())
		cancel()
		r.s.learnFrom(dead, mergeJob{p: r.s.projects[0], run: model.Run{TaskID: "a1"}, pr: prNumber})
		if got := r.memoryOf(projAlpha); len(got) != 0 {
			t.Errorf("memory = %+v, want none", got)
		}
	})
}
