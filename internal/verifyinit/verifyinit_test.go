package verifyinit_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	rtest "github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verifyinit"
)

const proj = "alpha"

var errGit = errors.New("fatal: not a git repository")

func lsTree(skill string) []string {
	return []string{"git", "ls-tree", "--name-only", "origin/main", "--", ".claude/skills/" + skill}
}

func testConfig(vr *config.VerifyRun) config.Config {
	return config.Config{
		Forges:      map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{"claude": {Runtime: config.RuntimeHerdr, Models: []string{"sonnet"}, DefaultModel: "sonnet"}},
		Projects:    []config.Project{{Name: proj, Forge: "gh", WorkerKind: "claude", Base: "main", Path: "/srv/alpha", VerifyRun: vr}},
	}
}

func newService(t *testing.T, vr *config.VerifyRun) (*verifyinit.Service, *rtest.RecordingRunner, *store.Store) {
	t.Helper()
	cfg := testConfig(vr)
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"),
		clock.NewManual(time.Date(2026, 12, 3, 5, 6, 7, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	rr := rtest.NewRecordingRunner(t)
	svc, err := verifyinit.New(verifyinit.Deps{Config: cfg, Store: st, Runner: rr, Intake: intake.New(cfg, st)})
	if err != nil {
		t.Fatal(err)
	}
	return svc, rr, st
}

func openTasks(t *testing.T, st *store.Store) []model.Task {
	t.Helper()
	ts, err := st.OpenTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func webRun() *config.VerifyRun { return &config.VerifyRun{Skill: "verify-web"} }

// see SCENARIOS VF-21: init queues a narrow, labelled PR task with the generated prompt.
func TestVF21InitQueuesNarrowTask(t *testing.T) {
	for name, app := range map[string]string{"default app": "", "explicit app": "web"} {
		t.Run(name, func(t *testing.T) {
			svc, rr, st := newService(t, webRun())
			rr.Expect(lsTree("verify-web"), rtest.Reply{})
			task, err := svc.Init(context.Background(), proj, app)
			if err != nil {
				t.Fatal(err)
			}
			rr.Done()
			got := openTasks(t, st)
			if len(got) != 1 || got[0].ID != task.ID {
				t.Fatalf("open tasks = %+v, want exactly %s", got, task.ID)
			}
			g := got[0]
			if g.Shape != model.ShapePR || !g.OwnerTask || g.State != model.TaskQueued {
				t.Errorf("task = %+v, want a queued owner PR task", g)
			}
			if diff := cmp.Diff([]string{".claude/skills/verify-*/**"}, g.AllowedPaths); diff != "" {
				t.Errorf("allowed_paths (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{model.LabelVerifyInit}, g.Labels); diff != "" {
				t.Errorf("labels (-want +got):\n%s", diff)
			}
			if !strings.HasPrefix(g.Prompt, "chore(verify): add the verify-web skill for alpha") {
				t.Errorf("prompt starts %q, want a Conventional Commit subject", g.Prompt)
			}
			for _, want := range []string{"create-verification-skill", ".claude/skills/verify-web/", "one real end-to-end run",
				"PR body", "Do not touch app code"} {
				if !strings.Contains(g.Prompt, want) {
					t.Errorf("prompt lacks %q:\n%s", want, g.Prompt)
				}
			}
		})
	}
}

// see SCENARIOS VF-22: every refusal queues nothing and names its fix.
func TestVF22InitRefusals(t *testing.T) {
	cases := []struct {
		name    string
		vr      *config.VerifyRun
		app     string
		project string
		pause   bool
		git     *rtest.Reply
		want    error
		fix     string
	}{
		{name: "no verify_run", vr: nil, want: verifyinit.ErrNoVerifyRun, fix: "add a verify_run block"},
		{name: "app names another dir", vr: webRun(), app: "api", want: verifyinit.ErrSkillMismatch, fix: "verify_run.skill: verify-api"},
		{name: "skill dir exists", vr: webRun(), git: &rtest.Reply{Stdout: ".claude/skills/verify-web\n"},
			want: verifyinit.ErrSkillExists, fix: "edit it"},
		{name: "project on pause", vr: webRun(), pause: true, want: verifyinit.ErrPaused, fix: "fanin resume alpha"},
		{name: "git unreadable", vr: webRun(), git: &rtest.Reply{Err: errGit}, want: errGit, fix: "origin/main"},
		{name: "unknown project", vr: webRun(), project: "nope", want: intake.ErrUnknownProject},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, rr, st := newService(t, c.vr)
			if c.git != nil {
				rr.Expect(lsTree("verify-web"), *c.git)
			}
			if c.pause {
				err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.RequestPause(ctx, proj)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			project := proj
			if c.project != "" {
				project = c.project
			}
			_, err := svc.Init(context.Background(), project, c.app)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if !strings.Contains(err.Error(), c.fix) {
				t.Errorf("err = %q, want the fix %q", err, c.fix)
			}
			rr.Done()
			if n := len(openTasks(t, st)); n != 0 {
				t.Errorf("%d tasks queued, want none", n)
			}
		})
	}
}
