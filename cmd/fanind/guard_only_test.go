package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// guardForge answers one green PR whose only file is a guarded one.
type guardForge struct {
	requiredForge
	patch string
}

func (f *guardForge) PR(context.Context, string, int) (forge.PR, error) {
	return forge.PR{Repo: prRepo, Number: 7, State: forge.StateOpen, Mergeable: forge.MergeableYes,
		HeadBranch: ghHeadBranch, HeadSHA: guardedHead, BaseBranch: baseBranch, Checks: []forge.Check{
			{Name: checkVet, State: forge.CheckSuccess}, {Name: gate.ReviewContext, State: forge.CheckSuccess}}}, nil
}

func (f *guardForge) BaseAhead(context.Context, string, string, string) (forge.BaseDiff, error) {
	return forge.BaseDiff{}, nil
}

func (f *guardForge) UpdateBranch(context.Context, string, int, string) (string, error) {
	return "", nil
}

func (f *guardForge) Runs(context.Context, string, string) (forge.RunState, error) {
	return forge.RunState{}, nil
}

func (f *guardForge) Patches(context.Context, string, int) ([]forge.FilePatch, error) {
	return []forge.FilePatch{{Path: guardedTest, Patch: f.patch}}, nil
}

func (f *guardForge) AddedFiles(context.Context, string, int) ([]string, error) { return nil, nil }

const (
	guardedTest = "quality/guard_test.go"
	guardedHead = "0a1b2c"
)

// see SCENARIOS QL-41
func TestMirrorGuardWithoutMirror(t *testing.T) {
	t.Run("QL-41_no_gate_mirror", func(t *testing.T) {
		p := config.Project{Name: project, Quality: &config.Quality{GuardPaths: []string{"quality/**"}}}
		if got := newMirrorRuns(nil, slog.Default()).For(p); got != nil {
			t.Errorf("mirror = %v, want none", got)
		}
	})
}

// see SCENARIOS QL-41
func TestForgesGuardWithoutMirror(t *testing.T) {
	for _, tc := range []struct {
		name, patch string
		verdict     gate.Verdict
		cause       gate.Cause
	}{
		{"QL-41_an_added_exception_line_is_red_for_the_owner", "@@ -1 +1,2 @@\n x\n+\tallow(\"a.go\")\n",
			gate.Red, gate.CauseOwner},
		{"QL-41_the_same_pr_without_the_line_passes", "@@ -1 +1 @@\n x\n", gate.Green, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &guardForge{requiredForge: requiredForge{files: []string{guardedTest}}, patch: tc.patch}
			fs, _, p := requiredRig(t, &f.requiredForge, 1)
			res, err := forge.NewResolver(map[string]forge.Named{"f": {Kind: forge.KindGitHub, Client: f}},
				map[string]string{project: "f"})
			if err != nil {
				t.Fatal(err)
			}
			fs.res = res
			p.Quality = &config.Quality{GuardPaths: []string{"quality/**"}}
			reader, target, err := fs.For(context.Background(), p, 7)
			if err != nil {
				t.Fatal(err)
			}
			got, err := gate.Read(context.Background(), reader, target)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff([]any{tc.verdict, tc.cause}, []any{got.Verdict, got.Cause}); diff != "" {
				t.Errorf("verdict (-want +got), reasons %v:\n%s", got.Reasons, diff)
			}
		})
	}
}
