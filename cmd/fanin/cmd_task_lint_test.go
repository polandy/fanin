package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
)

const (
	flagAccept = "--accept-warnings"
	flagCheck  = "--check"
	wholeTask  = "Add the retry.\nTests: one.\nDocs: fetch.md.\nRecommended model: opus."
)

func TestTaskAddRefusesAThinTaskIN26(t *testing.T) {
	st, url := startIntakeDaemon(t)
	code, out, errOut := taskRun(t, url, "task", "add", "--project", projAlpha, flagTask, "fix it")
	if code != cli.ExitUsage || out != "" || !strings.Contains(errOut, intake.WarnNoTests) ||
		!strings.Contains(errOut, flagAccept) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want a refusal naming the findings", code, out, errOut)
	}
	if ts := queued(t, st); len(ts) != 0 {
		t.Errorf("tasks = %+v; want none", ts)
	}
}

func TestTaskAddCheckIN27(t *testing.T) {
	st, url := startIntakeDaemon(t)
	code, _, errOut := taskRun(t, url, "task", "add", flagCheck, "--project", projAlpha, flagTask, "fix it")
	if code != cli.ExitUsage || !strings.Contains(errOut, "("+intake.WarnNoTests+")") {
		t.Errorf("IN-27: exit %d, stderr %q; want exit 2 and the findings", code, errOut)
	}
	code, out, errOut := taskRun(t, url, "task", "add", flagCheck, projectFlag, projAlpha, flagTask, "fix it")
	if code != cli.ExitUsage || !strings.Contains(out, "lane: ") {
		t.Errorf("IN-27: exit %d, stdout %q, stderr %q; want the lane of a refused check", code, out, errOut)
	}
	code, out, errOut = taskRun(t, url, "task", "add", flagCheck, "--project", projAlpha, flagTask, wholeTask,
		"--allow", "a/")
	if code != cli.ExitOK {
		t.Errorf("IN-27: exit %d, stdout %q, stderr %q; want a complete task accepted", code, out, errOut)
	}
	code, out, errOut = taskRun(t, url, "task", "add", flagCheck, flagAccept, "--project", projAlpha, flagTask, "fix it")
	if code != cli.ExitOK || !strings.Contains(out, "lane: ") {
		t.Errorf("IN-27: exit %d, stdout %q, stderr %q; want ok and the lane", code, out, errOut)
	}
	if ts := queued(t, st); len(ts) != 0 {
		t.Errorf("tasks = %+v; --check writes nothing", ts)
	}
}

func TestTaskAddCheckWeakKindIN31(t *testing.T) {
	_, url := startIntakeDaemonWith(t, config.WorkerKind{Models: []string{modelOpus}, Weak: new(true)})
	code, _, errOut := taskRun(t, url, "task", "add", flagCheck, flagAccept, "--project", projAlpha, flagTask, "fix it")
	if code != cli.ExitUsage || !strings.Contains(errOut, "weak worker kind claude") {
		t.Errorf("IN-31: exit %d, stderr %q; want the weak refusal despite --accept-warnings", code, errOut)
	}
}

func TestTaskImportLintIN29(t *testing.T) {
	st, url := startIntakeDaemon(t)
	file := filepath.Join(t.TempDir(), "batch.chain")
	if err := os.WriteFile(file, []byte("opus|one\nopus|two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {flagCheck}} {
		code, _, errOut := taskRun(t, url, append([]string{"task", "import", file, projectFlag, projAlpha}, args...)...)
		if code == cli.ExitOK || !strings.Contains(errOut, "alpha-batch-1") || !strings.Contains(errOut, "alpha-batch-2") {
			t.Errorf("IN-29 %v: exit %d, stderr %q; want both lines named", args, code, errOut)
		}
	}
	code, out, errOut := taskRun(t, url, "task", "import", file, "--project", projAlpha, flagCheck, flagAccept)
	if code != cli.ExitOK || len(queued(t, st)) != 0 {
		t.Fatalf("IN-29 check: exit %d, stdout %q, stderr %q; want ok and nothing queued", code, out, errOut)
	}
	code, out, errOut = taskRun(t, url, "task", "import", file, "--project", projAlpha, flagAccept)
	if code != cli.ExitOK || !strings.Contains(out, "2 added, 0 skipped") || len(queued(t, st)) != 2 {
		t.Fatalf("IN-29 import: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
