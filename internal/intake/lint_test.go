package intake

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func events(t *testing.T, st *store.Store) int {
	t.Helper()
	ev, err := st.EventsAfter(context.Background(), 0, 1000)
	if err != nil {
		t.Fatalf("EventsAfter: %v", err)
	}
	return len(ev)
}

// lintService is a service on a local project whose clone tracks files, or fails to list them with listErr.
func lintService(t *testing.T, strict bool, listErr error, files ...string) (*Service, *store.Store) {
	t.Helper()
	svc, st := thinService(t, strict)
	cfg := testConfig()
	cfg.Projects[0].Intake = config.Intake{MinTextChars: thinMin, Strict: strict}
	cfg.Projects[0].Host = config.HostLocal
	svc.cfg = cfg
	return svc.WithTracked(func(context.Context, config.Project) ([]string, error) { return files, listErr }), st
}

func endTask(t *testing.T, st *store.Store, id model.TaskID, state model.TaskState) {
	t.Helper()
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if state == model.TaskDone {
			if err := tx.SetTaskState(ctx, id, model.TaskRunning, "test"); err != nil {
				return err
			}
		}
		return tx.SetTaskState(ctx, id, state, "test")
	}); err != nil {
		t.Fatalf("SetTaskState: %v", err)
	}
}

func TestRefusalByDefaultIN26(t *testing.T) {
	ctx := context.Background()
	t.Run("IN-26_a_thin_add_is_refused_and_leaves_nothing", func(t *testing.T) {
		svc, st := thinService(t, false)
		_, err := svc.Enqueue(ctx, thinReq("fix it"))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Enqueue = %v; want ErrInvalid", err)
		}
		for _, want := range []string{WarnNoScope, WarnShortText, WarnNoTests, WarnNoDocs, WarnNoModel, "--accept-warnings"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not name %s", err, want)
			}
		}
		if ts, n := openTasks(t, st), events(t, st); len(ts) != 0 || n != 0 {
			t.Errorf("tasks = %v, events = %d; want none", ts, n)
		}
	})
	t.Run("IN-26_accept_warnings_queues_and_records_them", func(t *testing.T) {
		svc, st := thinService(t, false)
		r := thinReq("fix it")
		r.AcceptWarnings = true
		got, err := svc.Enqueue(ctx, r)
		if err != nil || len(got.Warnings) != 5 {
			t.Fatalf("Enqueue = %+v, %v; want five warnings", got.Warnings, err)
		}
		if ts := openTasks(t, st); len(ts) != 1 || len(ts[0].Warnings) != 5 {
			t.Errorf("tasks = %+v; want one with its warnings", ts)
		}
	})
	t.Run("IN-26_accept_warnings_does_not_pass_strict", func(t *testing.T) {
		svc, _ := thinService(t, true)
		r := thinReq("fix it")
		r.AcceptWarnings = true
		if _, err := svc.Enqueue(ctx, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("Enqueue = %v; want ErrInvalid", err)
		}
	})
	t.Run("IN-26_a_cancelled_call_queues_nothing", func(t *testing.T) {
		svc, st := thinService(t, false)
		done, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := svc.Enqueue(done, thinReq(fullText, "a/")); err == nil {
			t.Error("Enqueue = nil; want the store error")
		}
		if ts := openTasks(t, st); len(ts) != 0 {
			t.Errorf("tasks = %v; want none", ts)
		}
	})
}

func TestDryRunIN27(t *testing.T) {
	t.Run("IN-27_findings_are_the_answer_and_nothing_is_written", func(t *testing.T) {
		svc, st := thinService(t, false)
		got, err := svc.Check(context.Background(), thinReq("fix it"))
		if err != nil || len(got.Warnings) != 5 || got.Strict {
			t.Fatalf("Check = %+v, %v; want five findings, not strict", got, err)
		}
		if ts, n := openTasks(t, st), events(t, st); len(ts) != 0 || n != 0 {
			t.Errorf("tasks = %v, events = %d; want none", ts, n)
		}
		if err := got.Refusal(false); !errors.Is(err, ErrInvalid) {
			t.Errorf("Refusal(false) = %v; want ErrInvalid", err)
		}
		if err := got.Refusal(true); err != nil {
			t.Errorf("Refusal(true) = %v; want nil", err)
		}
	})
}

func TestAfterDoneIN28(t *testing.T) {
	ctx := context.Background()
	for _, state := range []model.TaskState{model.TaskDone, model.TaskCanceled} {
		t.Run("IN-28_after_a_"+string(state)+"_task", func(t *testing.T) {
			svc, st := thinService(t, false)
			first, err := svc.Enqueue(ctx, thinReq(fullText, "a/"))
			if err != nil {
				t.Fatalf("Enqueue: %v", err)
			}
			endTask(t, st, first.ID, state)
			r := thinReq(fullText, "a/")
			r.After = []model.TaskID{first.ID}
			got, err := svc.Check(ctx, r)
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if diff := cmp.Diff([]string{WarnAfterDone}, thinCodes(got.Warnings)); diff != "" {
				t.Errorf("codes (-want +got):\n%s", diff)
			}
		})
	}
}

const gateFile = "internal/gate/g.go"

func TestPathMissingIN28(t *testing.T) {
	ctx := context.Background()
	files := []string{fileReadme, gateFile, "cmd/x/testdata/a.golden", "web/[id]/page.js"}
	for _, tc := range []struct {
		name, path string
		missing    bool
	}{
		{"tracked_file", gateFile, false},
		{"directory", "internal/gate", false},
		{"directory_slash", "internal/", false},
		{"new_file_in_a_directory", "internal/gate/new.go", false},
		{"new_directory", "internal/fresh/", false},
		{"new_directory_glob", "internal/fresh/**", false},
		{"new_root_file", "NEW.md", false},
		{"glob", "cmd/**/testdata/**", false},
		{"escaped_bracket", `web/\[id\]/`, false},
		{"missing_parent", "internal/nope/deeper/x.go", true},
		{"missing_glob_parent", "nope/sub/**", true},
		{"missing_glob_dir", "nope/*.go", true},
	} {
		t.Run("IN-28_"+tc.name, func(t *testing.T) {
			svc, _ := lintService(t, false, nil, files...)
			got, err := svc.Check(ctx, thinReq(fullText, tc.path))
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			var want []string
			if tc.missing {
				want = []string{WarnPathMissing}
			}
			if diff := cmp.Diff(want, thinCodes(got.Warnings)); diff != "" {
				t.Errorf("codes (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("IN-28_an_unreadable_tracked_list_is_a_notice_and_no_refusal", func(t *testing.T) {
		svc, _ := lintService(t, true, errors.New("git broke"))
		got, err := svc.Enqueue(ctx, thinReq(fullText, "nope/sub/x.go"))
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		if diff := cmp.Diff([]string{WarnPathsUnchecked}, thinCodes(got.Warnings)); diff != "" {
			t.Errorf("codes (-want +got):\n%s", diff)
		}
		if _, err := svc.Enqueue(ctx, thinReq("fix it", "a")); !errors.Is(err, ErrInvalid) {
			t.Errorf("Enqueue = %v; want the other checks to refuse", err)
		}
	})
	t.Run("IN-28_another_host_is_a_notice", func(t *testing.T) {
		svc, _ := lintService(t, false, nil)
		cfg := testConfig()
		cfg.Projects[0].Host = "nuc"
		svc.cfg = cfg
		got, err := svc.Check(ctx, thinReq(fullText, "nope/sub/x.go"))
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		if diff := cmp.Diff([]string{WarnPathsUnchecked}, thinCodes(got.Warnings)); diff != "" {
			t.Errorf("codes (-want +got):\n%s", diff)
		}
	})
}

// fakeEnqueuer lints and queues by ID: lintErr answers Lint for an ID, lints and queues record the calls.
type fakeEnqueuer struct {
	lintErr map[model.TaskID]error
	lints   []model.TaskID
	queues  []model.TaskID
}

func (f *fakeEnqueuer) Lint(_ context.Context, r TaskRequest) error {
	f.lints = append(f.lints, r.ID)
	return f.lintErr[r.ID]
}

func (f *fakeEnqueuer) Enqueue(_ context.Context, r TaskRequest) (model.Task, error) {
	f.queues = append(f.queues, r.ID)
	return model.Task{}, nil
}

func chainOf(t *testing.T, text string, check bool) []TaskRequest {
	t.Helper()
	reqs, err := ChainRequests(projGH, "batch.chain", strings.NewReader(text))
	if err != nil {
		t.Fatalf("ChainRequests: %v", err)
	}
	for i := range reqs {
		reqs[i].Check = check
	}
	return reqs
}

const secondLine = "alpha-batch-2"

func TestImportIN29(t *testing.T) {
	ctx := context.Background()
	oneLine := strings.ReplaceAll(fullText, "\n", " ")
	t.Run("IN-29_one_bad_line_queues_nothing", func(t *testing.T) {
		svc, st := thinService(t, false)
		reqs := chainOf(t, "opus|"+oneLine+"\nopus|fix it\nopus|also thin\n", true)
		for i := range reqs {
			reqs[i].AllowedPaths = []string{"a/"}
		}
		added, _, err := Import(ctx, svc, reqs)
		if !errors.Is(err, ErrInvalid) || added != 0 {
			t.Fatalf("Import = %d, %v; want 0 and ErrInvalid", added, err)
		}
		for _, id := range []string{secondLine, "alpha-batch-3"} {
			if !strings.Contains(err.Error(), id) {
				t.Errorf("error %q does not name %s", err, id)
			}
		}
		if ts, n := openTasks(t, st), events(t, st); len(ts) != 0 || n != 0 {
			t.Errorf("tasks = %v, events = %d; want none", ts, n)
		}
	})
	t.Run("IN-29_a_line_naming_a_non_adjacent_earlier_line_queues_nothing", func(t *testing.T) {
		svc, st := thinService(t, false)
		file := "opus|Add the fetch retry\nopus|second\nopus|Needs Add the fetch retry on main\n"
		added, _, err := Import(ctx, svc, chainOf(t, file, false))
		if !errors.Is(err, ErrInvalid) || added != 0 || !strings.Contains(err.Error(), "alpha-batch-3") {
			t.Fatalf("Import = %d, %v; want line 3 refused and nothing added", added, err)
		}
		if ts := openTasks(t, st); len(ts) != 0 {
			t.Errorf("tasks = %v; want none", ts)
		}
	})
	t.Run("IN-29_a_second_import_skips_and_a_done_earlier_line_is_no_finding", func(t *testing.T) {
		svc, st := thinService(t, false)
		file := "opus|" + oneLine + "\n"
		for i, text := range []string{file, file + file} {
			reqs := chainOf(t, text, true)
			for j := range reqs {
				reqs[j].AllowedPaths = []string{"a/"}
			}
			added, skipped, err := Import(ctx, svc, reqs)
			if err != nil || added != 1 || skipped != i {
				t.Fatalf("import %d = %d, %d, %v; want 1, %d, nil", i, added, skipped, err, i)
			}
			if i == 0 {
				endTask(t, st, "alpha-batch-1", model.TaskDone)
			}
		}
	})
	t.Run("IN-29_a_store_error_in_the_lint_queues_nothing", func(t *testing.T) {
		broken := errors.New("disk full")
		f := &fakeEnqueuer{lintErr: map[model.TaskID]error{secondLine: broken}}
		added, _, err := Import(ctx, f, chainOf(t, "opus|a\nopus|b\nopus|c\n", false))
		if !errors.Is(err, broken) || added != 0 || len(f.lints) != 2 || len(f.queues) != 0 {
			t.Errorf("Import = %d, %v, lints %v, queues %v; want the error, two lints, no queue", added, err, f.lints, f.queues)
		}
	})
}
