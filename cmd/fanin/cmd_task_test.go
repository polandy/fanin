package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	modelOpus = "opus"
	flagTask  = "--task"
)

// startIntakeDaemon serves the API with intake over a real store; alpha is a GitHub project.
func startIntakeDaemon(t *testing.T) (*store.Store, string) {
	t.Helper()
	return startIntakeDaemonWith(t, config.WorkerKind{Models: []string{modelOpus}})
}

// startIntakeDaemonWith is startIntakeDaemon with claude as the given kind.
func startIntakeDaemonWith(t *testing.T, claude config.WorkerKind) (*store.Store, string) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(statusT0))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	cfg := config.Config{
		Forges:      map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{"claude": claude, intake.KindOpencode: {}},
		Projects:    []config.Project{{Name: projAlpha, Forge: "gh", WorkerKind: "claude"}},
	}
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	h, err := api.New(api.Config{Source: st, OwnerToken: statusToken, Clock: clock.NewManual(statusT0), Registry: reg,
		Projects: cfg.ProjectNames, Intake: intake.New(cfg, st)})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return st, srv.URL
}

func taskRun(t *testing.T, url string, args ...string) (int, string, string) {
	t.Helper()
	return runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, args...)
}

func queued(t *testing.T, st *store.Store) []model.Task {
	t.Helper()
	ts, err := st.OpenTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestTaskAddCommand(t *testing.T) {
	t.Run("PK-6_owner_task_is_queued_and_printed", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, out, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "fix it", "--model", modelOpus)
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 || !ts[0].OwnerTask || out != string(ts[0].ID)+"\n" {
			t.Errorf("exit %d, stdout %q, stderr %q, tasks %+v", code, out, errOut, ts)
		}
	})
	t.Run("PK-6_analyze_makes_an_analysis", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, "--analyze", "why?")
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 || ts[0].Shape != model.ShapeAnalysis {
			t.Errorf("exit %d, stderr %q, tasks %+v", code, errOut, ts)
		}
	})
	t.Run("PL-1_plan_makes_a_plan_task", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, "--plan", "split the store")
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 || ts[0].Shape != model.ShapePlan || ts[0].Prompt != "split the store" {
			t.Errorf("exit %d, stderr %q, tasks %+v", code, errOut, ts)
		}
	})
	t.Run("SC-1_allow_sets_the_scope", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "a", "--allow",
			"internal/scope/", "--allow", "docs/**")
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 || strings.Join(ts[0].AllowedPaths, ",") != "internal/scope/,docs/**" {
			t.Errorf("exit %d, stderr %q, tasks %+v", code, errOut, ts)
		}
	})
	t.Run("CH-65_a_lane_in_a_project_without_lanes_is_a_usage_error", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "a", "--lane", "ui")
		if code != cli.ExitUsage || len(queued(t, st)) != 0 || !strings.Contains(errOut, "runs no lanes") {
			t.Errorf("exit %d, stderr %q; want usage error 2 naming the missing lanes, nothing queued", code, errOut)
		}
	})
	t.Run("SC-1_an_absolute_allow_is_a_usage_error", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "a", "--allow", "/etc")
		if code != cli.ExitUsage || len(queued(t, st)) != 0 || !strings.Contains(errOut, "absolute") {
			t.Errorf("exit %d, stderr %q; want usage error 2 naming the absolute path, nothing queued", code, errOut)
		}
	})
	t.Run("CH-6_priority_high_is_queued_high", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "a", "--priority", "high")
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 || ts[0].Priority != model.PriorityHigh {
			t.Errorf("exit %d, stderr %q, tasks %+v", code, errOut, ts)
		}
	})
	for name, args := range map[string][]string{
		"CH-6_unknown_priority":  {flagTask, "a", "--priority", "urgent"},
		"task_with_analyze":      {flagTask, "a", "--analyze", "b"},
		"task_with_plan":         {flagTask, "a", "--plan", "b"},
		"plan_with_allow":        {"--plan", "b", "--allow", "docs/**"},
		"opencode_without_task":  {"--analyze", "b", "--worker", intake.KindOpencode},
		"unknown_model":          {flagTask, "a", "--model", "gpt-0"},
		"neither_task_nor_query": {},
		"no_project":             {flagTask, "a"},
	} {
		t.Run("PK-7_usage_error_"+name, func(t *testing.T) {
			st, url := startIntakeDaemon(t)
			full := append([]string{"task", "add", flagAccept}, args...)
			if name != "no_project" {
				full = append(full, "--project", projAlpha)
			}
			code, _, errOut := taskRun(t, url, full...)
			if code != cli.ExitUsage || len(queued(t, st)) != 0 {
				t.Errorf("exit %d, stderr %q, tasks %d; want usage error 2 and nothing queued", code, errOut,
					len(queued(t, st)))
			}
		})
	}
}

func TestTaskImportAndListCommands(t *testing.T) {
	st, url := startIntakeDaemon(t)
	file := filepath.Join(t.TempDir(), "batch.chain")
	write := func(s string) {
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("# c\nopus|one\n\nopus|two\n")
	code, out, errOut := taskRun(t, url, "task", "import", file, "--project", projAlpha, flagAccept)
	if code != cli.ExitOK || !strings.Contains(out, "2 added, 0 skipped") {
		t.Fatalf("CH-1 import: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	write("# c\nopus|one\n\nopus|two\nopus|three\n")
	code, out, errOut = taskRun(t, url, "task", "import", file, "--project", projAlpha, flagAccept)
	if code != cli.ExitOK || !strings.Contains(out, "1 added, 2 skipped") || len(queued(t, st)) != 3 {
		t.Fatalf("CH-1 re-import: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, _ = taskRun(t, url, "task", "list", "--project", projAlpha)
	if code != cli.ExitOK || !strings.Contains(out, "alpha-batch-5") || !strings.Contains(out, "after alpha-batch-4") {
		t.Errorf("list: exit %d, stdout %q", code, out)
	}
	if strings.Contains(out, "priority") {
		t.Errorf("CH-6 list shows a priority on normal tasks: %q", out)
	}
	code, _, errOut = taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "hot", "--priority", "high")
	if code != cli.ExitOK {
		t.Fatalf("add high: exit %d, stderr %q", code, errOut)
	}
	_, out, _ = taskRun(t, url, "task", "list", "--project", projAlpha)
	if !strings.Contains(out, "\thot\tpriority high\n") || strings.Count(out, "priority") != 1 {
		t.Errorf("CH-6 list does not mark the high task: %q", out)
	}
}

// see SCENARIOS CH-99, CH-100
func TestCH_100_the_started_level_reaches_the_store_from_add_edit_and_import(t *testing.T) {
	st, url := startIntakeDaemon(t)
	file := filepath.Join(t.TempDir(), "order.chain")
	if err := os.WriteFile(file, []byte("opus|one\nopus|two|after=alpha-order-1@started\nopus|three\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := taskRun(t, url, "task", "import", file, "--project", projAlpha, flagAccept); code != cli.ExitOK {
		t.Fatalf("import: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "four", "--after",
		"alpha-order-1@started"); code != cli.ExitOK {
		t.Fatalf("add: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := taskRun(t, url, "task", "edit", "alpha-order-3", "--after", "alpha-order-2@started"); code != cli.ExitOK {
		t.Fatalf("edit: exit %d, stderr %q", code, errOut)
	}
	want := map[string]model.TaskID{"one": "", "two": "alpha-order-1", "three": "alpha-order-2", "four": "alpha-order-1"}
	tasks := queued(t, st)
	if len(tasks) != len(want) {
		t.Fatalf("queued = %+v; want %d tasks", tasks, len(want))
	}
	for _, task := range tasks {
		on := want[task.Title]
		if on == "" && len(task.After) == 0 {
			continue
		}
		if len(task.After) != 1 || task.After[0] != on || task.LevelOf(on) != model.AfterStarted {
			t.Errorf("%s waits for %v, started %v; want the start of %s", task.Title, task.After, task.AfterStarted, on)
		}
	}
	code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "five", "--after", "A@begun")
	if code == cli.ExitOK || !strings.Contains(errOut, "started, merged or verified") {
		t.Errorf("add --after A@begun: exit %d, stderr %q; want a refusal with the three levels", code, errOut)
	}
}

// TestTaskModelFlags covers SCENARIOS MC-1 and MC-5: --label and --upgrade reach the stored task, and the list
// shows the chosen model with its rule.
func TestTaskModelFlags(t *testing.T) {
	st, url := startIntakeDaemon(t)
	code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "risky", "--label", "risky",
		"--label", "docs", "--upgrade")
	if code != cli.ExitOK {
		t.Fatalf("add: exit %d, stderr %q", code, errOut)
	}
	ts := queued(t, st)
	if len(ts) != 1 || !ts[0].Upgrade || len(ts[0].Labels) != 2 || ts[0].Labels[0] != "risky" {
		t.Fatalf("stored task = %+v, want upgrade and labels risky, docs", ts)
	}
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskModelChoice(ctx, ts[0].ID, modelOpus, "label:risky")
	}); err != nil {
		t.Fatal(err)
	}
	_, out, _ := taskRun(t, url, "task", "list", "--project", projAlpha)
	if !strings.Contains(out, "\tmodel opus (label:risky)\n") {
		t.Errorf("list = %q, want the model and its rule", out)
	}
}

func TestTaskAddPrintsTheIntakeWarningsIN14(t *testing.T) {
	st, url := startIntakeDaemon(t)
	code, out, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "fix it")
	ts := queued(t, st)
	if code != cli.ExitOK || len(ts) != 1 || out != string(ts[0].ID)+"\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q, tasks %+v; want the task queued and only its ID on stdout", code, out, errOut, ts)
	}
	for _, c := range []string{intake.WarnNoScope, intake.WarnNoTests, intake.WarnNoDocs, intake.WarnNoModel} {
		if !strings.Contains(errOut, "warning: ") || !strings.Contains(errOut, "("+c+")") {
			t.Errorf("stderr %q does not warn %s", errOut, c)
		}
	}
	if len(ts[0].Warnings) != 4 {
		t.Errorf("stored warnings = %+v; want four", ts[0].Warnings)
	}
}

func TestTaskAddPrintsTheDefaultScopeNoteIN22(t *testing.T) {
	var w wire.IntakeWarning
	w.Code = intake.WarnDefaultScope
	var buf bytes.Buffer
	printWarnings(cli.Output{Err: &buf}, "alpha-1", []wire.IntakeWarning{w, {Code: intake.WarnNoTests, Message: "m"}})
	got := buf.String()
	if !strings.Contains(got, "alpha-1: note: ") || !strings.Contains(got, "alpha-1: warning: m (no_tests)") {
		t.Errorf("stderr %q; want a note for the default scope and a warning for the finding", got)
	}
}
