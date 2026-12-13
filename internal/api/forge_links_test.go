package api

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const linkHead = "0123abc4567def89"

func newForgeEnv(t *testing.T, links ForgeLinker) *env {
	t.Helper()
	return newEnvConfig(t, func(c *Config) { c.ForgeLinks = links })
}

// seedLinked creates task t1 with a branch and two gate verdicts on different heads.
func seedLinked(t *testing.T, e *env) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t", Prompt: "t", Shape: model.ShapePR,
			Branch: "feat/links", PR: 7}); err != nil {
			return err
		}
		for _, h := range []string{"aaaaaaa1111111", linkHead} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "t1",
				Detail: structured(t, model.GateVerdict{Gate: forgeGH, State: model.VerdictPending, PR: 7, Repo: verdictRepo, Head: h, Summary: "pending"})}); err != nil {
				return err
			}
		}
		return nil
	})
}

// see SCENARIOS UI-29: the task read carries the forge URL bases and the commits the task's verdicts name.
func TestUI30TaskReadCarriesForgeLinks(t *testing.T) {
	var gotRepo string
	links := func(_ context.Context, project, repo string) forge.Links {
		gotRepo = repo
		if project != projAlpha {
			return forge.Links{}
		}
		return forge.NewLinks(forge.KindGitea, "https://gitea.example.org", repo)
	}
	e := newForgeEnv(t, links)
	seedLinked(t, e)
	got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	want := &wire.ForgeLinks{PR: "https://gitea.example.org/o/r/pulls/", Commit: "https://gitea.example.org/o/r/commit/",
		Branch: "https://gitea.example.org/o/r/src/branch/", Run: "https://gitea.example.org/o/r/actions/runs/"}
	if diff := cmp.Diff(want, got.Task.ForgeLinks); diff != "" {
		t.Errorf("UI-29 forge_links (-want +got):\n%s", diff)
	}
	if gotRepo != "o/r" {
		t.Errorf("UI-29 the linker got repo %q, want the verdict's o/r", gotRepo)
	}
	if diff := cmp.Diff([]string{"aaaaaaa1111111", linkHead}, got.Task.KnownSHAs); diff != "" {
		t.Errorf("UI-29 known_shas (-want +got):\n%s", diff)
	}
}

// see SCENARIOS UI-29: without a linker, or for a project without a forge URL, the task read has no links.
func TestUI30TaskReadWithoutForgeLinks(t *testing.T) {
	for name, links := range map[string]ForgeLinker{
		"no_linker":    nil,
		"no_forge_url": func(context.Context, string, string) forge.Links { return forge.Links{} },
	} {
		t.Run("UI-29_"+name, func(t *testing.T) {
			e := newForgeEnv(t, links)
			seedLinked(t, e)
			got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
			if err != nil {
				t.Fatalf("Task: %v", err)
			}
			if got.Task.ForgeLinks != nil {
				t.Errorf("UI-29 forge_links = %+v, want none", got.Task.ForgeLinks)
			}
		})
	}
}

// see SCENARIOS UI-30: a task with a PR carries its link in the snapshot and the task read, with or without a
// verdict; a task without a PR carries none; a fix task carries the origin it records.
func TestUI30TaskCarriesItsPRLink(t *testing.T) {
	links := func(_ context.Context, _, _ string) forge.Links {
		return forge.NewLinks(forge.KindGitea, "https://gitea.example.org", "o/r")
	}
	e := newForgeEnv(t, links)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		for _, task := range []model.Task{
			{ID: "t1", Project: projAlpha, Title: "t", Prompt: "t", Shape: model.ShapePR, PR: 7},
			{ID: "t2", Project: projAlpha, Title: "t", Prompt: "t", Shape: model.ShapePR},
		} {
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventFixOrigin, Project: projAlpha, TaskID: "t2",
			Detail: "fixes red main after #41", Attrs: model.Attrs{model.AttrPR: "41", model.AttrHead: linkHead}})
		return err
	})
	c := client.New(e.srv.URL, ownerToken, nil)
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	urls := map[string]string{}
	for _, task := range snap.Tasks {
		urls[task.ID] = task.PRURL
	}
	if want := map[string]string{"t1": "https://gitea.example.org/o/r/pulls/7", "t2": ""}; !cmp.Equal(want, urls) {
		t.Errorf("UI-30 snapshot pr_url (-want +got):\n%s", cmp.Diff(want, urls))
	}
	got, err := c.Task(context.Background(), "t2")
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	want := &wire.FixOrigin{PR: 41, PRURL: "https://gitea.example.org/o/r/pulls/41", Head: linkHead,
		Detail: "fixes red main after #41"}
	if diff := cmp.Diff(want, got.Task.FixOrigin); diff != "" {
		t.Errorf("UI-30 fix_origin (-want +got):\n%s", diff)
	}
}
