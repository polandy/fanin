package owner

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const dirtyFile = "a.go"

const lastID = model.TaskID("t3")

// chain adds t2 queued after t1 and t3 queued after t2, so two open tasks wait on t1.
func (e *env) chain(t *testing.T) {
	t.Helper()
	e.dependent(t)
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: lastID, Project: proj, Title: "last", Shape: model.ShapePR,
			After: []model.TaskID{nextID}})
	}); err != nil {
		t.Fatal(err)
	}
}

// optionOf returns the option of q labelled label.
func optionOf(t *testing.T, q model.OwnerQuestion, label string) model.Option {
	t.Helper()
	for _, o := range q.Options {
		if o.Label == label {
			return o
		}
	}
	t.Fatalf("question %q has no option %q: %v", q.Question, label, labelsOf(q))
	return model.Option{}
}

// see SCENARIOS OA-13..OA-16, MG-8, MG-17, AW-40
func TestStuckOptionsExplainThemselves(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *env) model.OwnerQuestion
		rec   string
		check func(t *testing.T, q model.OwnerQuestion)
	}{
		{"OA-13_a_failed_task_alone_recommends_resume_and_nothing_waits", func(t *testing.T, e *env) model.OwnerQuestion {
			e.to(t, failDetail, model.TaskFailed)
			return e.asked(t, taskID)
		}, StuckResume, func(t *testing.T, q model.OwnerQuestion) {
			got := optionOf(t, q, StuckCancel).Description
			if got != DescCancelAlone || strings.Contains(got, "0 open tasks") {
				t.Errorf("cancel = %q, want %q", got, DescCancelAlone)
			}
		}},
		{"OA-13_a_failed_task_counts_the_open_tasks_that_wait_on_it", func(t *testing.T, e *env) model.OwnerQuestion {
			e.chain(t)
			e.to(t, failDetail, model.TaskFailed)
			return e.asked(t, taskID)
		}, StuckResume, func(t *testing.T, q model.OwnerQuestion) {
			if got, want := optionOf(t, q, StuckCancel).Description, "Cancel this task; 2 open tasks that wait on it get stuck too"; got != want {
				t.Errorf("cancel = %q, want %q", got, want)
			}
			if got, want := optionOf(t, q, StuckReleaseDependents).Description, "Let the 1 tasks that wait on this one start without it"; got != want {
				t.Errorf("release dependents = %q, want %q", got, want)
			}
		}},
		{"OA-13_a_paused_task_recommends_resume", func(t *testing.T, e *env) model.OwnerQuestion {
			e.to(t, "paused r1: token budget spent", model.TaskPaused)
			return e.asked(t, taskID)
		}, StuckResume, nil},
		{"OA-14_a_wait_on_a_failed_task_recommends_release_naming_it", func(t *testing.T, e *env) model.OwnerQuestion {
			e.dependent(t)
			e.to(t, "", model.TaskFailed)
			return e.asked(t, nextID)
		}, StuckRelease, func(t *testing.T, q model.OwnerQuestion) {
			if got, want := optionOf(t, q, StuckRelease).Description, "Start it without waiting for t1"; got != want {
				t.Errorf("release = %q, want %q", got, want)
			}
		}},
		{"OA-16_a_blocked_worker_recommends_resume", func(t *testing.T, e *env) model.OwnerQuestion {
			e.waitOwner(t)
			return e.openOf(t, taskID)[0]
		}, StuckResume, nil},
		{"OA-16_a_stuck_gate_recommends_retry_gate", func(t *testing.T, e *env) model.OwnerQuestion {
			e.reportPR(t)
			e.waitOwner(t)
			return e.openOf(t, taskID)[0]
		}, StuckRetryGate, nil},
		{"PH-22_a_dirty_worktree_recommends_retry_gate_and_says_what_to_do_first", func(t *testing.T, e *env) model.OwnerQuestion {
			e.reportPR(t)
			e.to(t, DirtyTreeDetail("/srv/alpha-t1", []string{dirtyFile}, true), model.TaskNeedsOwner)
			return e.asked(t, taskID)
		}, StuckRetryGate, func(t *testing.T, q model.OwnerQuestion) {
			if got := optionOf(t, q, StuckRetryGate).Description; got != DescRetryGateDirty {
				t.Errorf("retry gate = %q, want %q", got, DescRetryGateDirty)
			}
			if got := labelsOf(q); got[len(got)-1] != StuckCancel {
				t.Errorf("options = %q, want cancel last", got)
			}
		}},
		{"MG-8_a_canceled_fix_task_recommends_keeping_the_hold", func(t *testing.T, e *env) model.OwnerQuestion {
			e.ciHeld(t)
			return e.openOf(t, taskID)[0]
		}, StuckKeepCIHold, nil},
		{"MG-17_a_fix_task_that_found_nothing_recommends_lift", func(t *testing.T, e *env) model.OwnerQuestion {
			e.ciNothing(t)
			return e.openOf(t, taskID)[0]
		}, StuckLiftCIHold, nil},
		{"AW-40_a_runaway_describes_cancel_and_redirect", func(t *testing.T, e *env) model.OwnerQuestion {
			e.parkRunaway(t)
			return e.openOf(t, taskID)[0]
		}, StuckCancel, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			q := tc.setup(t, e)
			for _, o := range q.Options {
				if strings.TrimSpace(o.Description) == "" || strings.Contains(o.Description, "%") {
					t.Errorf("option %q description = %q, want a filled text", o.Label, o.Description)
				}
			}
			if got := q.Options[q.Recommended].Label; got != tc.rec {
				t.Errorf("recommended = %q, want %q", got, tc.rec)
			}
			if tc.check != nil {
				tc.check(t, q)
			}
		})
	}
}

// asked asks the stuck question of id and returns it.
func (e *env) asked(t *testing.T, id model.TaskID) model.OwnerQuestion {
	t.Helper()
	if asked, err := e.svc.AskStuck(context.Background(), id, model.StopOther); err != nil || !asked {
		t.Fatalf("AskStuck(%s) = %v %v, want asked", id, asked, err)
	}
	qs := e.openOf(t, id)
	if len(qs) != 1 {
		t.Fatalf("questions of %s = %+v, want one", id, qs)
	}
	return qs[0]
}

// TestStuckDescriptionsLiveInTheTable fails when an option description is an inline literal in the package.
func TestStuckDescriptionsLiveInTheTable(t *testing.T) {
	for _, l := range []string{StuckResume, StuckRelease, StuckReleaseDependents, StuckCancel, StuckRetryGate,
		StuckMarkDone, StuckKeepCIHold, StuckLiftCIHold, StuckRequeueCIFix, StuckRedirect} {
		if stuckDescriptions[l] == "" {
			t.Errorf("stuckDescriptions[%q] is empty", l)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			kv, ok := n.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Description" {
				if _, lit := kv.Value.(*ast.BasicLit); lit {
					t.Errorf("%s: an inline description literal; add it to stuckDescriptions", fset.Position(kv.Pos()))
				}
			}
			return true
		})
	}
}

// see SCENARIOS PH-22
func TestDirtyTreeDetail(t *testing.T) {
	many := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12"}
	for _, tc := range []struct {
		name    string
		files   []string
		merging bool
		want    string
	}{
		{"PH-22_files", []string{"a.go", "b.go"}, false, "uncommitted changes in a.go, b.go;"},
		{"PH-22_files_and_a_merge", []string{dirtyFile}, true, "uncommitted changes in a.go and a merge in progress;"},
		{"PH-22_a_merge_alone", nil, true, "/srv/x has a merge in progress;"},
		{"PH-22_a_long_list_is_cut", many, false, "9, 10 and 2 more;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DirtyTreeDetail("/srv/x", tc.files, tc.merging)
			if !strings.HasPrefix(got, DirtyTreeMarker) || !strings.Contains(got, tc.want) {
				t.Errorf("detail = %q, want %q", got, tc.want)
			}
		})
	}
}
