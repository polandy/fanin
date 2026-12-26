package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// listedFiles answers the changed files of every PR.
type listedFiles struct {
	files []string
	err   error
}

func (l listedFiles) Files(context.Context, string, int) ([]string, error) { return l.files, l.err }

const outsideFile = "README.md"

// see SCENARIOS SC-62
func TestReviewGetsTheFilesOutside(t *testing.T) {
	const text = "add the widget"
	files := listedFiles{files: []string{"internal/new.go", outsideFile}}
	outside := func(t *testing.T, mode config.ScopeMode, labels []string, l listedFiles) (review.OutsideScope, error) {
		t.Helper()
		f, cfg, _, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		p := betaOf(t, cfg)
		p.ScopeMode, p.Path = mode, t.TempDir()
		st := storetest.Open(t, clock.NewManual(t0))
		if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t1", Project: p.Name, Title: "x", Prompt: text, Labels: labels,
				Shape: model.ShapePR, AllowedPaths: []string{"internal/"}})
		}); err != nil {
			t.Fatal(err)
		}
		return f.outsideScope(t.Context(), st, p, "t1", l, ghRepo, ghPRNumber, hexHead)
	}
	want := review.OutsideScope{Files: []string{outsideFile}, Task: text}
	for _, tc := range []struct {
		name   string
		mode   config.ScopeMode
		labels []string
		want   review.OutsideScope
	}{
		{"SC-62_a_hint_gives_the_names_and_the_task_text", config.ScopeAdvise, nil, want},
		{"SC-62_enforce_gives_nothing", config.ScopeEnforce, nil, review.OutsideScope{}},
		{"SC-61_a_learn_task_gives_nothing", config.ScopeAdvise, []string{model.LabelLearn}, review.OutsideScope{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := outside(t, tc.mode, tc.labels, files)
			if d := cmp.Diff(tc.want, got); err != nil || d != "" {
				t.Errorf("outsideScope err %v (-want +got):\n%s", err, d)
			}
		})
	}
	t.Run("SC-62_an_unreadable_file_list_is_an_error", func(t *testing.T) {
		broken := errors.New("gh: 502")
		if got, err := outside(t, config.ScopeAdvise, nil, listedFiles{err: broken}); !errors.Is(err, broken) {
			t.Errorf("outsideScope = %+v, %v; want the read error", got, err)
		}
	})
}
