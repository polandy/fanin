package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	rtest "github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verifyinit"
)

const (
	kindClaude = "claude"
	verbBogus  = "nope"
)

func startVerifyInitDaemon(t *testing.T, rr *rtest.RecordingRunner) (*store.Store, string) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(statusT0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg := config.Config{
		Forges:      map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{kindClaude: {Models: []string{modelOpus}}},
		Projects: []config.Project{{Name: projAlpha, Forge: "gh", WorkerKind: kindClaude, Base: "main", Path: "/srv/alpha",
			VerifyRun: &config.VerifyRun{Skill: "verify-web"}}},
	}
	vi, err := verifyinit.New(verifyinit.Deps{Config: cfg, Store: st, Runner: rr, Intake: intake.New(cfg, st)})
	if err != nil {
		t.Fatal(err)
	}
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	h, err := api.New(api.Config{Source: st, OwnerToken: statusToken, Clock: clock.NewManual(statusT0), Registry: reg,
		Projects: cfg.ProjectNames(), VerifyInit: vi})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return st, srv.URL
}

var lsTreeWeb = []string{"git", "ls-tree", "--name-only", "origin/main", "--", ".claude/skills/verify-web"}

// see SCENARIOS VF-23: the CLI prints the task id of the queued setup task.
func TestVF23VerifyInitCommand(t *testing.T) {
	t.Run("queues and prints the task", func(t *testing.T) {
		rr := rtest.NewRecordingRunner(t)
		rr.Expect(lsTreeWeb, rtest.Reply{})
		st, url := startVerifyInitDaemon(t, rr)
		code, out, errOut := taskRun(t, url, verifyCmd, "init", projAlpha)
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 || out != string(ts[0].ID)+"\n" {
			t.Errorf("exit %d, stdout %q, stderr %q, tasks %+v", code, out, errOut, ts)
		}
	})
	t.Run("a refusal names the fix and queues nothing", func(t *testing.T) {
		rr := rtest.NewRecordingRunner(t)
		rr.Expect(lsTreeWeb, rtest.Reply{Stdout: ".claude/skills/verify-web\n"})
		st, url := startVerifyInitDaemon(t, rr)
		code, _, errOut := taskRun(t, url, verifyCmd, "init", projAlpha, "--app", "web")
		if code == cli.ExitOK || !strings.Contains(errOut, "edit it") || len(queued(t, st)) != 0 {
			t.Errorf("exit %d, stderr %q, tasks %d", code, errOut, len(queued(t, st)))
		}
	})
	t.Run("usage", func(t *testing.T) {
		for _, args := range [][]string{{verifyCmd}, {verifyCmd, "init"}, {verifyCmd, verbBogus, projAlpha}, {verifyCmd, "init", "a", "b"}} {
			if code, _, _ := taskRun(t, "http://127.0.0.1:1", args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want usage", args, code)
			}
		}
	})
}
