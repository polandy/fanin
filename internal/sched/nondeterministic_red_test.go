package sched

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	flakyUITest = "ex.com/p.TestShared"
	flakyUILog  = "test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestShared (0.01s)\n" +
		"test\tRun tests\t2026-12-01T10:00:00Z FAIL\tex.com/p\t0.1s\n"
)

// setSourcePaths sets the project's source_paths key, failing the test while the key does not exist.
func setSourcePaths(t *testing.T, p *config.Project, src []string) {
	t.Helper()
	f := reflect.ValueOf(p).Elem().FieldByName("SourcePaths")
	if !f.IsValid() {
		t.Fatal("config.Project has no SourcePaths: the source_paths key is missing")
	}
	f.Set(reflect.ValueOf(src))
}

// nondetRig is a PR rig whose project lists source paths, whose PR is red on flakyUITest and changes files.
func nondetRig(t *testing.T, mt *fakeMainTests, src []string, files ...string) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	setSourcePaths(t, &cfg.Projects[0], src)
	r := prRig(t, cfg, redPR())
	r.failLog = &fakeFailLog{log: flakyUILog}
	r.f.files = files
	if mt != nil {
		r.mainTests = mt
	}
	r.start()
	return r
}

// seedGreenHead records a green gate verdict of task on an earlier head of its PR.
func (r *mergeRig) seedGreenHead(task model.TaskID, head string) {
	r.t.Helper()
	detail, attrs, err := model.GateVerdict{State: model.VerdictGreen, PR: 42, Head: head}.Record()
	if err != nil {
		r.t.Fatal(err)
	}
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: task,
			Detail: detail, Attrs: attrs})
		return err
	})
}

// see SCENARIOS TR-11
func TestNondeterministicRed(t *testing.T) {
	passes := func() *fakeMainTests { return &fakeMainTests{res: MainTest{Head: "abc1234", Passed: true}} }
	srcPaths := []string{"internal/**", "cmd/**"}
	ciOnly := []string{"scripts/ci.sh", "docs/dev/plan.md"}

	t.Run("TR-11_a_red_test_that_passes_on_main_on_a_diff_without_source_queues_a_fix_and_no_nudge", func(t *testing.T) {
		r := nondetRig(t, passes(), srcPaths, ciOnly...)
		a1 := r.startPR("a1", "")
		r.report(a1, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		fixes := r.fixTasks()
		if len(fixes) != 1 || !strings.Contains(fixes[0].Title, flakyUITest) {
			t.Fatalf("fix tasks = %v, want one for %s", fixes, flakyUITest)
		}
		for _, want := range []string{"root cause", "never a retry"} {
			if !strings.Contains(fixes[0].Prompt, want) {
				t.Errorf("fix task prompt lacks %q:\n%s", want, fixes[0].Prompt)
			}
		}
		if got := r.events("a1", model.EventWorkerNudged); len(got) != 0 {
			t.Errorf("worker_nudged = %v, want none", got)
		}
		if got := r.rt.sent(a1.Worker.Agent); len(got) != 0 {
			t.Errorf("sent to the worker = %q, want none", got)
		}
	})

	t.Run("TR-11_a_green_earlier_head_of_the_PR_counts_when_main_cannot_be_read", func(t *testing.T) {
		r := nondetRig(t, nil, srcPaths, ciOnly...)
		a1 := r.startPR("a1", "")
		r.seedGreenHead("a1", "older-head")
		r.report(a1, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := r.fixTasks(); len(got) != 1 {
			t.Fatalf("fix tasks = %v, want one", got)
		}
		if got := r.events("a1", model.EventWorkerNudged); len(got) != 0 {
			t.Errorf("worker_nudged = %v, want none", got)
		}
	})

	t.Run("TR-11_a_diff_that_touches_source_keeps_the_branch_red_and_nudges_the_worker", func(t *testing.T) {
		r := nondetRig(t, passes(), srcPaths, "internal/ui/view.go")
		a1 := r.startPR("a1", "")
		text := r.redRound(a1, 1)
		if want := flakyUITest + " passes on main"; !strings.Contains(text, want) {
			t.Errorf("fix nudge = %q, want %q", text, want)
		}
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none", got)
		}
		if diff := r.events("a1", model.EventWorkerNudged); len(diff) != 1 {
			t.Errorf("worker_nudged = %v, want one", diff)
		}
	})

	t.Run("TR-11_a_test_red_on_main_too_keeps_the_normal_red_path", func(t *testing.T) {
		r := nondetRig(t, &fakeMainTests{res: MainTest{Head: "abc1234"}}, srcPaths, ciOnly...)
		a1 := r.startPR("a1", "")
		r.redRound(a1, 1)
		if got := r.events("a1", model.EventWorkerNudged); len(got) != 1 {
			t.Errorf("worker_nudged = %v, want one", got)
		}
	})

	t.Run("TR-11_unreadable_files_keep_the_normal_red_path", func(t *testing.T) {
		r := nondetRig(t, passes(), srcPaths, ciOnly...)
		r.f.filesErr = errFilesDown
		a1 := r.startPR("a1", "")
		r.redRound(a1, 1)
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none", got)
		}
	})

	t.Run("TR-11_no_source_paths_leaves_the_rule_off", func(t *testing.T) {
		r := nondetRig(t, passes(), nil, ciOnly...)
		a1 := r.startPR("a1", "")
		r.redRound(a1, 1)
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none", got)
		}
	})
}
