package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	qLastCurate = `labels LIKE ? ORDER BY created_at DESC`
	curateMD    = "CLAUDE.md"
)

// curateProject is learnProject with curate_after n.
func curateProject(n int) config.Project {
	p := learnProject()
	p.Learn.CurateAfter, p.Learn.MaxPerWeek = n, 20
	return p
}

// merged creates the merged learn task id of cause.
func (r *learnRig) merged(id model.TaskID, cause model.RedCause) {
	r.t.Helper()
	err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: learn.Title(cause),
			Shape: model.ShapePR, State: model.TaskDone, Labels: []string{model.LabelLearn}}); err != nil {
			return err
		}
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: id, Project: projAlpha, Cause: cause, Count: 3,
			Threshold: 3, Window: evalWindow}); err != nil {
			return err
		}
		return tx.MarkLearnMerged(ctx, id, "c-"+string(id))
	})
	if err != nil {
		r.t.Fatal(err)
	}
	r.s.d.Clock.(*clock.Manual).Advance(time.Minute)
}

// curates reads the curate tasks of project alpha, oldest first.
func (r *learnRig) curates() []model.Task {
	r.t.Helper()
	var out []model.Task
	err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		all, err := tx.ProjectTasks(ctx, projAlpha)
		out = slices.DeleteFunc(all, func(t model.Task) bool { return !slices.Contains(t.Labels, learn.LabelCurate) })
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *learnRig) curate(p config.Project) error {
	r.t.Helper()
	return r.s.curate(r.t.Context(), p)
}

// TestCurateTrigger: see SCENARIOS LR-15, LR-16, LR-17; either trigger queues one curate task, never two open.
func TestCurateTrigger(t *testing.T) {
	t.Run("LR-15_curate_after_learn_merges_queues_one_curate_task", func(t *testing.T) {
		r := newLearnRig(t, nil)
		p := curateProject(3)
		r.merged("l1", model.RedLint)
		r.merged("l2", model.RedCoverage)
		if err := r.curate(p); err != nil || len(r.curates()) != 0 {
			t.Fatalf("curate after 2 merges = %v, %d tasks; want none below curate_after 3", err, len(r.curates()))
		}
		r.merged("l3", model.RedTest)
		if err := r.curate(p); err != nil {
			t.Fatal(err)
		}
		got := r.curates()
		if len(got) != 1 {
			t.Fatalf("curate tasks = %+v, want one", got)
		}
		c := got[0]
		if c.Title != learn.CurateTitle || c.Shape != model.ShapePR || c.State != model.TaskQueued || !c.OwnerTask ||
			!slices.Contains(c.Labels, model.LabelLearn) || !cmp.Equal(c.AllowedPaths, learnPaths) {
			t.Errorf("curate task = %+v, want a queued learn PR task with learn.allowed_paths", c)
		}
		for _, want := range []string{"task l1", "task l2", "task l3", "merge commit c-l3", "cause test"} {
			if !strings.Contains(c.Prompt, want) {
				t.Errorf("curate text lacks %q:\n%s", want, c.Prompt)
			}
		}
	})
	t.Run("LR-17_never_more_than_one_open_and_the_next_counts_from_the_last", func(t *testing.T) {
		r := newLearnRig(t, nil)
		p := curateProject(2)
		r.merged("l1", model.RedLint)
		r.merged("l2", model.RedLint)
		for range 2 {
			if err := r.curate(p); err != nil {
				t.Fatal(err)
			}
		}
		r.merged("l3", model.RedLint)
		r.merged("l4", model.RedLint)
		if err := r.curate(p); err != nil || len(r.curates()) != 1 {
			t.Fatalf("curate with one open = %v, %d tasks; want still one", err, len(r.curates()))
		}
		first := r.curates()[0]
		r.sql(`UPDATE tasks SET state = 'done' WHERE id = '` + string(first.ID) + `'`)
		if err := r.curate(p); err != nil {
			t.Fatal(err)
		}
		got := r.curates()
		if len(got) != 2 || strings.Contains(got[1].Prompt, "task l1,") || !strings.Contains(got[1].Prompt, "task l4") {
			t.Fatalf("curate tasks = %+v, want a second listing only the merges since the first", got)
		}
		r.sql(`UPDATE tasks SET state = 'failed' WHERE id = '` + string(got[1].ID) + `'`)
		if err := r.curate(p); err != nil || len(r.curates()) != 2 {
			t.Fatalf("curate with no merge since the last = %v, %d tasks; want still two", err, len(r.curates()))
		}
	})
	t.Run("LR-16_the_instruction_budget_trips_with_one_new_merge", func(t *testing.T) {
		r := newLearnRig(t, nil)
		p := curateProject(5)
		p.Path = t.TempDir()
		if err := os.WriteFile(filepath.Join(p.Path, curateMD), []byte(strings.Repeat("x", 50)), 0o600); err != nil {
			t.Fatal(err)
		}
		p.Learn.InstructionBudget = 40
		if err := r.curate(p); err != nil || len(r.curates()) != 0 {
			t.Fatalf("over budget without a learn merge = %v, %d tasks; want none", err, len(r.curates()))
		}
		r.merged("l1", model.RedLint)
		p.Learn.InstructionBudget = 50
		if err := r.curate(p); err != nil || len(r.curates()) != 0 {
			t.Fatalf("at the budget = %v, %d tasks; want none", err, len(r.curates()))
		}
		p.Learn.InstructionBudget = 40
		if err := r.curate(p); err != nil {
			t.Fatal(err)
		}
		got := r.curates()
		if len(got) != 1 || !strings.Contains(got[0].Prompt, "50 characters") {
			t.Fatalf("curate tasks = %+v, want one naming the 50 characters", got)
		}
	})
	t.Run("LR-15_without_allowed_paths_nothing_is_queued", func(t *testing.T) {
		r := newLearnRig(t, nil)
		p := curateProject(1)
		p.Learn.AllowedPaths = nil
		r.merged("l1", model.RedLint)
		if err := r.curate(p); err != nil || len(r.curates()) != 0 {
			t.Errorf("curate without allowed_paths = %v, %d tasks; want none", err, len(r.curates()))
		}
	})
	t.Run("LR-18_the_curate_text_carries_the_lessons_memory", func(t *testing.T) {
		r := newLearnRig(t, nil)
		p := curateProject(1)
		p.Lessons.MemoryChars = 1500
		r.merged("l1", model.RedLint)
		err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AddLearnEntry(ctx, model.LearnEntry{Project: projAlpha, Cause: model.RedLint,
				Rule: memoryRule, TaskID: "z0"})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.curate(p); err != nil {
			t.Fatal(err)
		}
		if got := r.curates(); len(got) != 1 || !strings.Contains(got[0].Prompt, memoryRule) {
			t.Errorf("curate tasks = %+v, want one carrying the lessons memory", got)
		}
	})
}

// TestCurateScope: see SCENARIOS LR-20; a curate task's PR that touches a workflow or a guard config lies outside
// its allowed_paths, so fanin/scope refuses it.
func TestCurateScope(t *testing.T) {
	r := newLearnRig(t, nil)
	r.merged("l1", model.RedLint)
	if err := r.curate(curateProject(1)); err != nil {
		t.Fatal(err)
	}
	c := r.curates()[0]
	files := []string{curateMD, workflowFile, ".gitea/workflows/ci.yml", "scripts/check-coverage.sh"}
	if diff := cmp.Diff(files[1:], scope.Outside(c.AllowedPaths, files)); diff != "" {
		t.Errorf("outside scope (-want +got):\n%s", diff)
	}
}

// TestCurateFaults: an unreadable store or checkout is an error of the pass and queues nothing (SCENARIOS LR-15).
func TestCurateFaults(t *testing.T) {
	p := curateProject(1)
	p.Lessons.MemoryChars = 1500
	for _, tc := range []struct {
		name, frag string
		nth        int
	}{
		{"LR-15_unreadable_last_curate", qLastCurate, 1},
		{"LR-15_unreadable_merged_rows", qLearnRows, 1},
		{"LR-15_unreadable_lessons", qLessons, 1},
		{"LR-17_unreadable_last_curate_in_the_transaction", qLastCurate, 2},
		{"LR-15_unreadable_task_id", qNextTaskID, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLearnRig(t, nil)
			r.merged("l1", model.RedLint)
			r.failQuery(tc.frag, tc.nth)
			if err := r.curate(p); !errors.Is(err, errStoreFault) {
				t.Errorf("curate = %v, want the store fault", err)
			}
			r.failQuery("", 0)
			if got := r.curates(); len(got) != 0 {
				t.Errorf("curate tasks = %+v, want none", got)
			}
		})
	}
	t.Run("LR-16_an_unreadable_checkout_is_an_error", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.merged("l1", model.RedLint)
		q := curateProject(5)
		q.Path = filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(q.Path, []byte("not a dir"), 0o600); err != nil {
			t.Fatal(err)
		}
		q.Learn.InstructionBudget = 10
		if err := r.curate(q); err == nil || len(r.curates()) != 0 {
			t.Errorf("curate over an unreadable checkout = %v, %d tasks; want an error and none", err,
				len(r.curates()))
		}
	})
	t.Run("LR-15_an_unwritable_task_is_an_error", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.merged("l1", model.RedLint)
		r.sql(`CREATE TRIGGER fault_tasks BEFORE INSERT ON tasks BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		if err := r.curate(p); err == nil {
			t.Error("curate on an unwritable store = nil, want an error")
		}
	})
	t.Run("LR-15_the_pass_logs_and_goes_on_when_curate_fails", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.s.projects = []config.Project{p}
		r.merged("l1", model.RedLint)
		r.failQuery(qLastCurate, 1)
		r.s.evaluateLearn(t.Context())
		r.failQuery("", 0)
		if got := r.curates(); len(got) != 0 {
			t.Errorf("curate tasks = %+v, want none after the fault", got)
		}
		r.s.evaluateLearn(t.Context())
		if got := r.curates(); len(got) != 1 {
			t.Errorf("curate tasks = %d, want one from the next pass", len(got))
		}
	})
}

// curatePR is a green PR whose body folds lesson id.
func curatePR(id string) forge.PR {
	pr := greenPR()
	pr.Body = "Curated.\n\n## Removed rules\n- none\n\n## Folded lessons\n- lesson " + id + ": now a lint rule\n"
	return pr
}

// TestCurateFoldsLessons: see SCENARIOS LR-19; the merge of a curate PR drops the lessons its body folds, and only
// of a curate task.
func TestCurateFoldsLessons(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name   string
		labels []string
		want   int
	}{
		{"LR-19_a_curate_merge_drops_the_folded_entry", []string{model.LabelLearn, learn.LabelCurate}, 1},
		{"LR-19_another_task_folds_nothing", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, memoryConfig(mergeConfig()))
			var ids []int64
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				for _, rule := range []string{memoryRule, "Run the whole suite."} {
					id, err := tx.AddLearnEntry(ctx, model.LearnEntry{Project: projAlpha, Cause: model.RedLint,
						Rule: rule, TaskID: "z0"})
					if err != nil {
						return err
					}
					ids = append(ids, id)
				}
				return nil
			})
			r.f.prs = []forge.PR{curatePR(strconv.FormatInt(ids[0], 10))}
			r.start()
			task := ownerTask("c1")
			task.Labels = tc.labels
			r.addTask(task)
			r.until(r.runIn(RunID("c1", 1), model.RunWorking))
			r.report(r.run(RunID("c1", 1)), donePR)
			r.until(r.taskIn("c1", model.TaskDone))
			got := r.memoryOf(projAlpha)
			if len(got) != tc.want || got[len(got)-1].ID != ids[1] {
				t.Errorf("memory = %+v, want %d entries ending with %d", got, tc.want, ids[1])
			}
		})
	}
}

// TestCurateFoldFaults: an unreadable task or memory, or an unwritable removal, is an error of the fold and drops
// nothing (SCENARIOS LR-19).
func TestCurateFoldFaults(t *testing.T) {
	seed := func(r *learnRig) int64 {
		var id int64
		err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "c1", Project: projAlpha, Shape: model.ShapePR,
				Labels: []string{model.LabelLearn, learn.LabelCurate}}); err != nil {
				return err
			}
			var err error
			id, err = tx.AddLearnEntry(ctx, model.LearnEntry{Project: projAlpha, Cause: model.RedLint, Rule: memoryRule,
				TaskID: "z0"})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	run := func(r *learnRig, task model.TaskID, body string) error {
		return r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := fold(ctx, tx, projAlpha, task, body)
			return err
		})
	}
	for _, tc := range []struct {
		name  string
		task  model.TaskID
		frag  string
		fault string
	}{
		{"LR-19_an_unknown_task_is_an_error", "c-missing", "", ""},
		{"LR-19_an_unreadable_memory_is_an_error", "c1", qLessons, ""},
		{"LR-19_an_unwritable_removal_is_an_error", "c1", "",
			`CREATE TRIGGER fault_entry BEFORE DELETE ON learn_entries BEGIN SELECT RAISE(ABORT, 'injected fault'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLearnRig(t, nil)
			id := seed(r)
			if tc.fault != "" {
				r.sql(tc.fault)
			}
			r.failQuery(tc.frag, 1)
			body := curatePR(strconv.FormatInt(id, 10)).Body
			if err := run(r, tc.task, body); err == nil {
				t.Error("fold = nil error, want one")
			}
			r.failQuery("", 0)
			if got, err := r.st.LearnEntries(t.Context(), projAlpha); err != nil || len(got) != 1 {
				t.Errorf("entries = %+v, %v; want the entry kept", got, err)
			}
		})
	}
	t.Run("LR-19_an_unknown_or_repeated_id_is_skipped", func(t *testing.T) {
		r := newLearnRig(t, nil)
		id := seed(r)
		body := "## Folded lessons\n- lesson " + strconv.FormatInt(id, 10) + ": a\n- lesson " +
			strconv.FormatInt(id, 10) + ": again\n- lesson 999: unknown\n"
		if err := run(r, "c1", body); err != nil {
			t.Fatal(err)
		}
		if got, err := r.st.LearnEntries(t.Context(), projAlpha); err != nil || len(got) != 0 {
			t.Errorf("entries = %+v, %v; want the folded one dropped once", got, err)
		}
	})
}
