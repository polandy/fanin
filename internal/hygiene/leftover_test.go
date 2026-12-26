package hygiene_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	shot   = ".shots/login.png"
	source = "a.go"
)

// fakeFiles lists files as the PR's and reads those of base; fileErr fails every read.
type fakeFiles struct {
	files    []string
	base     map[string]bool
	filesErr error
	fileErr  error
}

func (f fakeFiles) Files(context.Context, string, int) ([]string, error) { return f.files, f.filesErr }

func (f fakeFiles) File(_ context.Context, _, ref, path string) ([]byte, error) {
	switch {
	case f.fileErr != nil:
		return nil, f.fileErr
	case ref == base && f.base[path]:
		return []byte("x"), nil
	}
	return nil, forge.ErrNotFound
}

// see SCENARIOS SC-63
func TestLeftovers(t *testing.T) {
	run := func(t *testing.T, mode config.ScopeMode, files hygiene.Files) (string, error) {
		t.Helper()
		r := testutil.NewRecordingRunner(t)
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), testutil.Reply{})
		req := request(goodTitle)
		req.Project.ScopeMode = mode
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r, Files: files}.Run(t.Context(), req)
		return strings.Join(rep.Violations, "\n"), err
	}
	for _, f := range []string{shot, "web/shots/a.png", ".screenshots/a.png", ".logs/run.log", ".idea/x.xml", "a/.DS_Store",
		"Thumbs.db", "a.go~", ".a.go.swp", "a.go.orig", "a.go.rej"} {
		t.Run("SC-63_"+f+"_is_named", func(t *testing.T) {
			got, err := run(t, config.ScopeAdvise, fakeFiles{files: []string{source, f}})
			if err != nil || !strings.Contains(got, f) || strings.Contains(got, source+",") {
				t.Errorf("violations = %q, %v; want only %s", got, err, f)
			}
		})
	}
	t.Run("SC-63_a_file_the_base_tracks_and_a_source_file_are_none", func(t *testing.T) {
		got, err := run(t, config.ScopeAdvise, fakeFiles{files: []string{shot, source, "docs/screenshots/a.png", "shots.go",
			"internal/merge/testdata/a.go.orig", "testdata/a.go.rej"},
			base: map[string]bool{shot: true}})
		if err != nil || got != "" {
			t.Errorf("violations = %q, %v; want none", got, err)
		}
	})
	t.Run("SC-63_enforce_names_nothing", func(t *testing.T) {
		if got, err := run(t, config.ScopeEnforce, fakeFiles{files: []string{shot}}); err != nil || got != "" {
			t.Errorf("violations = %q, %v; want none", got, err)
		}
	})
	t.Run("SC-63_the_names_are_capped", func(t *testing.T) {
		var files []string
		for i := range 30 {
			files = append(files, fmt.Sprintf("shots/%02d.png", i))
		}
		got, err := run(t, config.ScopeAdvise, fakeFiles{files: files})
		if err != nil || strings.Count(got, ".png") != 20 {
			t.Errorf("violations = %q, %v; want 20 names", got, err)
		}
	})
	for name, files := range map[string]hygiene.Files{
		"no_reader":            nil,
		"unreadable_list":      fakeFiles{filesErr: errBoom},
		"unreadable_base_file": fakeFiles{files: []string{shot}, fileErr: errBoom},
	} {
		t.Run("SC-63_"+name+"_is_an_error", func(t *testing.T) {
			if got, err := run(t, config.ScopeAdvise, files); !errors.Is(err, hygiene.ErrFiles) {
				t.Errorf("Run = %q, %v; want ErrFiles", got, err)
			}
		})
	}
}
