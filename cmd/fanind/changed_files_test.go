package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

type fakePRReader struct {
	head      string
	files     []string
	viewErr   error
	filesErr  error
	fileReads int
}

func (f *fakePRReader) PRView(context.Context, config.Project, int) (forge.PR, error) {
	return forge.PR{HeadSHA: f.head}, f.viewErr
}

func (f *fakePRReader) PRFiles(context.Context, config.Project, int) ([]string, error) {
	f.fileReads++
	return f.files, f.filesErr
}

func TestChangedFiles(t *testing.T) {
	p := config.Project{Name: "changed"}
	t.Run("CH-25_files_are_read_once_per_head", func(t *testing.T) {
		src := &fakePRReader{head: "h1", files: []string{"a.go"}}
		c := newChangedFiles(src)
		for range 3 {
			got, err := c.PRFiles(t.Context(), p, 7)
			if err != nil || cmp.Diff([]string{"a.go"}, got) != "" {
				t.Fatalf("PRFiles = %v, %v, want [a.go]", got, err)
			}
		}
		if src.fileReads != 1 {
			t.Errorf("file reads = %d, want 1 for one head", src.fileReads)
		}
		src.head, src.files = "h2", []string{"b.go"}
		if got, _ := c.PRFiles(t.Context(), p, 7); cmp.Diff([]string{"b.go"}, got) != "" {
			t.Errorf("PRFiles after a new head = %v, want [b.go]", got)
		}
	})

	t.Run("CH-25_an_unreadable_view_or_file_list_is_an_error", func(t *testing.T) {
		boom := errors.New("down")
		for name, src := range map[string]*fakePRReader{
			"unreadable-view": {viewErr: boom}, "unreadable-list": {head: "h", filesErr: boom},
		} {
			if _, err := newChangedFiles(src).PRFiles(t.Context(), p, 7); !errors.Is(err, boom) {
				t.Errorf("%s: err = %v, want %v", name, err, boom)
			}
		}
	})
}
