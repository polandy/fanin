package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/lesson"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	lessonWeek = 7 * 24 * time.Hour
	ruleGofmt  = "gofmt"
	ruleWrap   = "wrap-with-w"
	srcA0      = model.LessonSourceReview + "a0"
	ruleNames  = "names"
	ruleStale  = "stale-rule"
)

// qualityConfig is mergeConfig with a quality block on the first project.
func qualityConfig(promoteAfter, limit int) config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Quality = &config.Quality{Mirror: "make lessons", PromoteAfter: promoteAfter, AutoTaskLimit: limit,
		LessonDecayWeeks: 8, LessonBudgetBytes: 2048}
	return cfg
}

func (h *harness) lessons(archived bool) []model.Lesson {
	h.t.Helper()
	list, err := h.st.Lessons(h.t.Context(), projAlpha, archived)
	if err != nil {
		h.t.Fatalf("Lessons: %v", err)
	}
	return list
}

func (h *harness) hitLesson(hit model.LessonHit) {
	h.t.Helper()
	hit.Project = projAlpha
	if err := h.st.Transition(h.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.HitLesson(ctx, hit)
	}); err != nil {
		h.t.Fatalf("HitLesson: %v", err)
	}
}

// checkTasks lists the titles of the project's check proposal tasks.
func (h *harness) checkTasks() []string {
	h.t.Helper()
	tasks, err := h.st.ProjectTasks(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatalf("ProjectTasks: %v", err)
	}
	out := []string{}
	for _, task := range tasks {
		if strings.HasPrefix(task.Title, lesson.ProposalTitle) {
			out = append(out, task.Title)
		}
	}
	return out
}

// specFor builds the run spec of task in the first project.
func (h *harness) specFor(ctx context.Context, task model.Task) (runtime.RunSpec, error) {
	task.Project, task.Shape = projAlpha, model.ShapePR
	spec, _, err := h.s.spec(ctx, h.cfg.Projects[0], task, "", "", "")
	return spec, err
}

func finding(rule string, layer model.Layer, text string) model.Finding {
	return model.Finding{Rule: rule, Layer: layer, Path: "lesson.go", Severity: model.SeverityMajor, Lesson: text}
}

// see SCENARIOS QL-25, QL-26
func TestReviewLessons(t *testing.T) {
	parallel(t)
	t.Run("QL-25_each_finding_hits_its_rule_as_a_lesson", func(t *testing.T) {
		r, rv := reviewRig(t, qualityConfig(5, 3), noReviewPR(headFirst), greenAt(headFirst))
		rv.findings = []model.Finding{finding(ruleWrap, model.LayerReview, "wrap errors with %w"),
			finding(ruleWrap, model.LayerReview, ""), finding(ruleNames, model.LayerHuman, "")}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		got := map[string]model.Lesson{}
		for _, l := range r.lessons(false) {
			got[l.Rule] = l
		}
		w := got[ruleWrap]
		if w.Hits != 2 || w.Text != "wrap errors with %w" || w.Source != model.LessonSourceReview+"a1" {
			t.Errorf("wrap-errors = %+v, want 2 hits, its text and source review:a1", w)
		}
		if n := got[ruleNames]; n.Hits != 1 || n.Text != ruleNames || n.Layer != model.LayerHuman {
			t.Errorf("names = %+v, want 1 hit with the rule key as text", n)
		}
	})
	t.Run("QL-25_a_project_without_quality_records_no_lesson", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		rv.findings = []model.Finding{finding(ruleWrap, model.LayerReview, "x")}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.lessons(false); len(got) != 0 {
			t.Errorf("lessons = %+v, want none", got)
		}
	})
	t.Run("QL-26_a_review_moves_decayed_lessons_to_the_archive", func(t *testing.T) {
		r, rv := reviewRig(t, qualityConfig(5, 3), noReviewPR(headFirst), greenAt(headFirst))
		r.hitLesson(model.LessonHit{Rule: ruleStale, Layer: model.LayerReview, Source: srcA0})
		r.clk.Advance(9 * lessonWeek)
		rv.findings = []model.Finding{finding("new", model.LayerReview, "")}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		var hot, arch []string
		for _, l := range r.lessons(false) {
			hot = append(hot, l.Rule)
		}
		for _, l := range r.lessons(true) {
			arch = append(arch, l.Rule)
		}
		if diff := cmp.Diff([]string{"new"}, hot); diff != "" {
			t.Errorf("hot (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{ruleStale}, arch); diff != "" {
			t.Errorf("archive (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS QL-29, QL-7, QL-9
func TestLessonProposals(t *testing.T) {
	parallel(t)
	t.Run("QL-7_QL-29_an_enforceable_lesson_at_promote_after_opens_one_check_task", func(t *testing.T) {
		r, rv := reviewRig(t, qualityConfig(2, 3), noReviewPR(headFirst), greenAt(headFirst))
		rv.findings = []model.Finding{finding(ruleGofmt, model.LayerCheck, "run gofmt"),
			finding(ruleGofmt, model.LayerCheck, ""), finding("prose", model.LayerReview, ""),
			finding("prose", model.LayerReview, "")}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{lesson.ProposalTitle + ruleGofmt}, r.checkTasks()); diff != "" {
			t.Errorf("check tasks (-want +got):\n%s", diff)
		}
		for _, l := range r.lessons(false) {
			if (l.Rule == ruleGofmt) == (l.Proposal == "") {
				t.Errorf("lesson %s has proposal %q", l.Rule, l.Proposal)
			}
			if l.Rule != ruleGofmt {
				continue
			}
			task := r.task(l.Proposal)
			for _, want := range []string{ruleGofmt, "run gofmt", "check", "2 hits"} {
				if !strings.Contains(task.Prompt, want) {
					t.Errorf("check task prompt %q lacks %q", task.Prompt, want)
				}
			}
			if !task.OwnerTask || task.Shape != model.ShapePR {
				t.Errorf("check task = %+v, want an owner PR task", task)
			}
		}
	})
	t.Run("QL-29_a_lesson_below_promote_after_opens_none", func(t *testing.T) {
		r, rv := reviewRig(t, qualityConfig(3, 3), noReviewPR(headFirst), greenAt(headFirst))
		rv.findings = []model.Finding{finding(ruleGofmt, model.LayerCompiler, ""), finding(ruleGofmt, model.LayerCompiler, "")}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.checkTasks(); len(got) != 0 {
			t.Errorf("check tasks = %v, want none", got)
		}
	})
	t.Run("QL-9_QL-29_the_auto_task_limit_holds_back_further_proposals", func(t *testing.T) {
		r, rv := reviewRig(t, qualityConfig(1, 1), noReviewPR(headFirst), greenAt(headFirst))
		rv.findings = []model.Finding{finding("b-check", model.LayerCheck, ""), finding("a-check", model.LayerCheck, "")}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{lesson.ProposalTitle + "a-check"}, r.checkTasks()); diff != "" {
			t.Errorf("check tasks (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS QL-28
func TestLessonsInWorkerPrompt(t *testing.T) {
	parallel(t)
	specOf := func(h *harness) (string, error) {
		var out string
		var err error
		h.onLoop(func(ctx context.Context) {
			var spec runtime.RunSpec
			spec, err = h.specFor(ctx, ownerTask("a1"))
			out = spec.Prompt
		})
		return out, err
	}
	t.Run("QL-28_hot_prose_lessons_are_in_the_prompt_in_order", func(t *testing.T) {
		h := newHarness(t, qualityConfig(2, 3))
		h.hitLesson(model.LessonHit{Rule: "once", Text: "say it once", Layer: model.LayerReview, Source: srcA0})
		for range 2 {
			h.hitLesson(model.LessonHit{Rule: "twice", Text: "say it twice", Layer: model.LayerReview, Source: srcA0})
		}
		h.hitLesson(model.LessonHit{Rule: "lint-rule", Text: "lint it", Layer: model.LayerCheck, Source: srcA0})
		h.start()
		got, err := specOf(h)
		if err != nil {
			t.Fatalf("spec: %v", err)
		}
		day := h.clk.Now().Format(time.DateOnly)
		block := lesson.Heading + "\n- say it twice (rule twice, 2 hits, last " + day + ")\n" +
			"- say it once (rule once, 1 hit, last " + day + ")\n"
		if !strings.Contains(got, block) {
			t.Errorf("prompt lacks the lessons block %q:\n%s", block, got)
		}
		if strings.Contains(got, "lint it") {
			t.Errorf("prompt carries the enforceable lesson as prose")
		}
	})
	t.Run("QL-28_a_decayed_lesson_is_not_in_the_prompt", func(t *testing.T) {
		h := newHarness(t, qualityConfig(2, 3))
		h.hitLesson(model.LessonHit{Rule: ruleStale, Text: "stale news", Layer: model.LayerReview, Source: srcA0})
		h.clk.Advance(8 * lessonWeek)
		h.start()
		got, err := specOf(h)
		if err != nil {
			t.Fatalf("spec: %v", err)
		}
		if strings.Contains(got, lesson.Heading) {
			t.Errorf("prompt has a lessons block:\n%s", got)
		}
	})
	t.Run("QL-28_a_project_without_quality_gets_no_block", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		h.hitLesson(model.LessonHit{Rule: "x", Text: "x it", Layer: model.LayerReview, Source: srcA0})
		h.start()
		got, err := specOf(h)
		if err != nil {
			t.Fatalf("spec: %v", err)
		}
		if strings.Contains(got, lesson.Heading) {
			t.Errorf("prompt has a lessons block:\n%s", got)
		}
	})
	t.Run("QL-28_an_unreadable_store_refuses_the_spawn", func(t *testing.T) {
		h, q := queryFaulted(t, qualityConfig(2, 3))
		h.start()
		err := h.failedOn(q, "FROM lessons", 0, func(ctx context.Context) error {
			_, err := h.specFor(ctx, ownerTask("a1"))
			return err
		})
		if !errors.Is(err, errStoreFault) {
			t.Errorf("spec = %v, want the store fault", err)
		}
	})
}
