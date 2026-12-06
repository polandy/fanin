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
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// Check names of the required-checks tests.
const (
	checkVet    = "vet"
	checkCI     = "ci"
	checkRender = "render"
)

// requiredForge answers the required checks of a branch and counts the reads.
type requiredForge struct {
	forge.Forge
	names []string
	err   error
	reads int
}

func (f *requiredForge) RequiredChecks(context.Context, string, string) ([]string, error) {
	f.reads++
	return f.names, f.err
}

func requiredRig(t *testing.T, f *requiredForge, calls int) (*forges, *clock.Manual, config.Project) {
	t.Helper()
	res, err := forge.NewResolver(map[string]forge.Named{"f": {Kind: forge.KindGitHub, Client: f}},
		map[string]string{project: "f"})
	if err != nil {
		t.Fatal(err)
	}
	r := testutil.NewRecordingRunner(t)
	t.Cleanup(r.Done)
	for range calls {
		r.Expect([]string{gitBin, "-C", readsDir, gitRemote, gitGetURL, gitOrigin}, testutil.Reply{Stdout: "git@github.com:o/r.git\n"})
	}
	clk := clock.NewManual(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC))
	p := config.Project{Name: project, Path: readsDir, Base: "main"}
	p.Gate.RequiredChecks = []string{checkVet}
	return &forges{res: res, runner: r, clock: clk}, clk, p
}

// see SCENARIOS GH-27
func TestForgesRequiredChecks(t *testing.T) {
	ctx := context.Background()
	t.Run("GH-27_the_target_requires_the_configured_and_the_branch_protection_checks", func(t *testing.T) {
		f := &requiredForge{names: []string{checkCI, checkVet, checkRender}}
		fs, _, p := requiredRig(t, f, 1)
		_, tg, err := fs.For(ctx, p, 7)
		if diff := cmp.Diff([]string{checkVet, checkCI, checkRender}, tg.Required); err != nil || diff != "" {
			t.Errorf("Required = %v, %v (-want +got):\n%s", tg.Required, err, diff)
		}
	})
	t.Run("GH-27_the_read_is_cached_per_project_until_it_expires", func(t *testing.T) {
		f := &requiredForge{names: []string{checkCI}}
		fs, clk, p := requiredRig(t, f, 3)
		for range 2 {
			if _, _, err := fs.For(ctx, p, 7); err != nil {
				t.Fatal(err)
			}
		}
		if f.reads != 1 {
			t.Fatalf("reads = %d, want 1 within the cache lifetime", f.reads)
		}
		clk.Advance(requiredChecksTTL)
		if _, _, err := fs.For(ctx, p, 7); err != nil || f.reads != 2 {
			t.Errorf("reads = %d, err %v, want 2 after the cache expired", f.reads, err)
		}
	})
	t.Run("GH-27_an_unreadable_branch_protection_is_an_error_never_no_requirements", func(t *testing.T) {
		errRead := errors.New("boom")
		f := &requiredForge{err: errRead}
		fs, _, p := requiredRig(t, f, 1)
		if _, _, err := fs.For(ctx, p, 7); !errors.Is(err, errRead) {
			t.Errorf("err = %v, want the read error", err)
		}
	})
}

// see SCENARIOS QL-16
func TestForgesOwnerPathsFile(t *testing.T) {
	f := &requiredForge{}
	fs, _, p := requiredRig(t, f, 1)
	p.Gate.OwnerPathsFile = ".fanin/owner-paths"
	_, tg, err := fs.For(context.Background(), p, 7)
	if err != nil || tg.OwnerPathsFile != p.Gate.OwnerPathsFile {
		t.Errorf("OwnerPathsFile = %q, %v, want %q", tg.OwnerPathsFile, err, p.Gate.OwnerPathsFile)
	}
}
