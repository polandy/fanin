package main

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// aheadForge answers a compare with commits and records its sides.
type aheadForge struct {
	forge.Forge
	commits          int
	err              error
	repo, base, head string
}

func (f *aheadForge) BaseAhead(_ context.Context, repo, base, head string) (forge.BaseDiff, error) {
	f.repo, f.base, f.head = repo, base, head
	return forge.BaseDiff{Commits: f.commits}, f.err
}

func (f *aheadForge) UpdateBranch(context.Context, string, int, string) (string, error) {
	return "", nil
}

// see SCENARIOS MG-43
func TestForgesOnBase(t *testing.T) {
	const commit = "c0ffee"
	offline := errors.New("offline")
	for _, tc := range []struct {
		name    string
		commits int
		err     error
		want    bool
	}{
		{"a_commit_the_base_holds_is_on_it", 0, nil, true},
		{"a_commit_with_more_than_the_base_is_not", 1, nil, false},
		{"an_unreadable_compare_is_an_error", 0, offline, false},
	} {
		t.Run("MG-43_"+tc.name, func(t *testing.T) {
			f := &aheadForge{commits: tc.commits, err: tc.err}
			fs, p := assetRig(t, f, 1)
			got, err := fs.OnBase(t.Context(), p, commit)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("OnBase = %v, %v; want %v, %v", got, err, tc.want, tc.err)
			}
			if f.repo != prRepo || f.base != commit || f.head != p.Base {
				t.Errorf("compared %s: %s beyond %s; want %s: %s beyond %s", f.repo, f.base, f.head, prRepo, commit, p.Base)
			}
		})
	}

	t.Run("MG-43_a_forge_without_a_compare_is_an_error", func(t *testing.T) {
		fs, p := assetRig(t, &requiredForge{}, 0)
		if on, err := fs.OnBase(t.Context(), p, commit); on || !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("OnBase = %v, %v; want %v", on, err, forge.ErrInvalidRequest)
		}
	})

	origin := []string{gitBin, "-C", readsDir, gitRemote, gitGetURL, gitOrigin}
	forged := testutil.Reply{Stdout: "git@github.com:worker/r.git\n"}
	for _, tc := range []struct {
		name  string
		reads []testutil.Reply
	}{
		{"now", []testutil.Reply{{Stdout: originURL}, forged}},
		{"before_and_restored", []testutil.Reply{forged, {Stdout: originURL}, forged}},
	} {
		t.Run("MG-43_an_origin_that_named_another_repo_"+tc.name+"_answers_nothing", func(t *testing.T) {
			f := &aheadForge{}
			fs, p := assetRig(t, f, 0)
			r := testutil.NewRecordingRunner(t)
			fs.runner = r
			for _, reply := range tc.reads {
				r.Expect(origin, reply)
			}
			for range len(tc.reads) - 1 {
				if _, err := fs.repo(t.Context(), p); err != nil {
					t.Fatal(err)
				}
			}
			if on, err := fs.OnBase(t.Context(), p, commit); on || !errors.Is(err, errOriginMoved) || f.repo != "" {
				t.Errorf("OnBase = %v, %v after a compare in %q; want %v and no compare", on, err, f.repo, errOriginMoved)
			}
			r.Done()
		})
	}

	t.Run("MG-43_an_unreadable_origin_is_an_error", func(t *testing.T) {
		fs, p := assetRig(t, &aheadForge{}, 0)
		r := testutil.NewRecordingRunner(t)
		fs.runner = r
		r.Expect(origin, testutil.Reply{ExitCode: 2, Stderr: "no such remote"})
		if on, err := fs.OnBase(t.Context(), config.Project{Name: p.Name, Path: p.Path}, commit); on || err == nil {
			t.Errorf("OnBase = %v, %v; want the unreadable origin", on, err)
		}
	})
}
