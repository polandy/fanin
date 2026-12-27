package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// descHead is the head every descForge PR is at.
const descHead = "abc123"

// descForge is a forge with one PR body and file list.
type descForge struct {
	forge.Forge
	body            string
	files           []string
	prErr, filesErr error
}

func (f descForge) PR(context.Context, string, int) (forge.PR, error) {
	return forge.PR{Body: f.body, HeadSHA: descHead}, f.prErr
}

func (f descForge) Files(context.Context, string, int) ([]string, error) { return f.files, f.filesErr }

// TestPRDescriptionsAW66 covers SCENARIOS AW-66: fanind reads the PR, its files and the recorded decisions.
func TestPRDescriptionsAW66(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, clock.NewManual(time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)))
	err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, State: model.RunWorking}); err != nil {
			return err
		}
		_, err := tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "simpler"})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	run := model.Run{ID: "r1", TaskID: "t1"}
	const item = "## Decisions (self)\n- parse or read? docs/dev/spec/review.md\n"
	unreadable := errors.New("forge down")
	for _, tc := range []struct {
		name      string
		forge     descForge
		loop      string
		reads     int
		wantItems int
		wantErr   error
	}{
		{"AW-66_complete", descForge{body: item, files: []string{"docs/dev/spec/review.md"}}, config.LoopFanin, 1, 0, nil},
		{"AW-66_recorded_and_not_named", descForge{body: "## Summary\n"}, config.LoopFanin, 1, 1, nil},
		{"AW-66_linked_spec_not_changed", descForge{body: item}, config.LoopFanin, 1, 1, nil},
		{"AW-66_unreadable_pr", descForge{prErr: unreadable}, config.LoopFanin, 1, 0, unreadable},
		{"AW-66_unreadable_files", descForge{body: item, filesErr: unreadable}, config.LoopFanin, 1, 0, unreadable},
		{"AW-66_no_forge_without_loop_fanin", descForge{}, "", 0, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, p := assetRig(t, tc.forge, tc.reads)
			p.Loop = tc.loop
			d := prDescriptions{cfg: config.Config{Projects: []config.Project{p}}, st: st, forges: fs}
			got, err := d.Missing(ctx, run, 42)
			if !errors.Is(err, tc.wantErr) || len(got.Missing) != tc.wantItems {
				t.Errorf("Missing = %v, %v; want %d items and %v", got, err, tc.wantItems, tc.wantErr)
			}
			wantHead := descHead
			if tc.reads == 0 || tc.wantErr != nil {
				wantHead = ""
			}
			if got.Head != wantHead {
				t.Errorf("Head = %q, want %q", got.Head, wantHead)
			}
		})
	}
	t.Run("AW-66_unknown_project_and_task", func(t *testing.T) {
		fs, _ := assetRig(t, descForge{}, 0)
		d := prDescriptions{cfg: config.Config{}, st: st, forges: fs}
		got, err := d.Missing(ctx, run, 42)
		if diff := cmp.Diff(model.DescriptionRead{}, got); diff != "" || !errors.Is(err, forge.ErrUnknownProject) {
			t.Errorf("Missing = %v, %v; want ErrUnknownProject", got, err)
		}
		if _, err := d.Missing(ctx, model.Run{ID: "r9", TaskID: "t9"}, 42); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown task: %v, want ErrNotFound", err)
		}
	})
}
