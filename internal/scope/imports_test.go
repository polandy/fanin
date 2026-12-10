package scope_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/scope"
)

const (
	modPrefix  = "github.com/polandy/fanin/"
	oldStats   = `"` + modPrefix + `internal/stats"`
	newModel   = `"` + modPrefix + `internal/model"`
	otherPkg   = `"` + modPrefix + `internal/other"`
	callerFile = "cmd/fanin/main.go"
)

var importScope = []string{"internal/model/", "internal/stats/"}

func patch(lines ...string) forge.FilePatch {
	s := "@@ -1,5 +1,5 @@\n"
	for _, l := range lines {
		s += l + "\n"
	}
	return forge.FilePatch{Path: callerFile, Patch: s}
}

func TestImportFollowUpsSC18(t *testing.T) {
	tests := []struct {
		name  string
		patch forge.FilePatch
		want  []string
	}{
		{"pure import rewrite", patch(" import (", "-\t"+oldStats, "+\t"+newModel, " )"), []string{callerFile}},
		{"import and qualifier rename", patch("-\t"+oldStats, "+\t"+newModel, " x",
			"-\tv := stats.Count(a)", "+\tv := model.Count(a)"), []string{callerFile}},
		{"single-line import", patch("-import "+oldStats, "+import "+newModel), []string{callerFile}},
		{"rewrite plus logic change", patch("-\t"+oldStats, "+\t"+newModel,
			"-\tv := stats.Count(a)", "+\tv := model.Count(a) + 1"), nil},
		{"added logic line", patch("-\t"+oldStats, "+\t"+newModel, "+\tdoMore()"), nil},
		{"import of out-of-scope package", patch("-\t"+oldStats, "+\t"+otherPkg), nil},
		{"qualifier rename without import change", patch("-\tv := stats.Count(a)", "+\tv := model.Count(a)"), nil},
		{"non-go file", forge.FilePatch{Path: "docs/x.md", Patch: patch("-\t"+oldStats, "+\t"+newModel).Patch}, nil},
		{"no hunks", forge.FilePatch{Path: callerFile}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := tt.patch.Path
			if file == "" {
				file = callerFile
			}
			got := scope.ImportFollowUps(importScope, []string{file}, []forge.FilePatch{tt.patch})
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Fatalf("ImportFollowUps -want +got:\n%s", diff)
			}
		})
	}
}

type patchForge struct {
	fakeForge
	patches []forge.FilePatch
	err     error
}

func (p *patchForge) Patches(context.Context, string, int) ([]forge.FilePatch, error) {
	return p.patches, p.err
}

func TestPostImportFollowUpSC18(t *testing.T) {
	good := patch("-\t"+oldStats, "+\t"+newModel)
	bad := patch("-\t"+oldStats, "+\t"+newModel, "+\tdoMore()")
	tests := []struct {
		name  string
		patch forge.FilePatch
		want  forge.StatusState
		desc  string
	}{
		{"pure rewrite passes", good, forge.StatusSuccess, scope.DescriptionInside + "; " + scope.DescriptionFollowUp + callerFile},
		{"logic change stays red", bad, forge.StatusFailure, scope.DescriptionOutside + callerFile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &patchForge{fakeForge: fakeForge{files: []string{"internal/model/a.go", callerFile}},
				patches: []forge.FilePatch{tt.patch}}
			got, err := scope.Post(context.Background(), f, repo, number, head, importScope)
			if err != nil {
				t.Fatalf("Post = %v", err)
			}
			want := []forge.Status{{Repo: repo, SHA: head, Context: scope.Context, State: tt.want, Description: tt.desc}}
			if diff := cmp.Diff(want, f.posted); diff != "" || got != tt.want {
				t.Fatalf("posted -want +got:\n%s", diff)
			}
		})
	}
}

func TestPostPatchesUnreadableSC18(t *testing.T) {
	f := &patchForge{fakeForge: fakeForge{files: []string{callerFile}}, err: forge.ErrUnreadable}
	if _, err := scope.Post(context.Background(), f, repo, number, head, importScope); err == nil {
		t.Fatal("Post = nil, want an error")
	}
	if len(f.posted) != 0 {
		t.Fatalf("posted %v on an unreadable diff, want nothing", f.posted)
	}
}
