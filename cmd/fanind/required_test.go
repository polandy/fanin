package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// Check names of the required-checks tests.
const (
	checkVet    = "vet"
	checkCI     = "ci"
	checkRender = "render"
)

// requiredForGlob is the verify_run.required_for glob of the verify tests.
const requiredForGlob = "internal/"

// requiredForge answers the required checks of a branch and counts the reads.
type requiredForge struct {
	forge.Forge
	names []string
	err   error
	reads int
	files []string
	ferr  error
}

func (f *requiredForge) Files(context.Context, string, int) ([]string, error) {
	return f.files, f.ferr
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

// see SCENARIOS GH-118
func TestGH118ForgesFullChecks(t *testing.T) {
	fs, _, p := requiredRig(t, &requiredForge{}, 1)
	p.Gate.FullChecks = []string{checkRender}
	_, tg, err := fs.For(context.Background(), p, 7)
	if diff := cmp.Diff([]string{checkRender}, tg.FullChecks); err != nil || diff != "" {
		t.Errorf("FullChecks = %v, %v (-want +got):\n%s", tg.FullChecks, err, diff)
	}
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

// see SCENARIOS QL-59: the gate gets the project's shared ratchet files, the only owner paths a tightening diff leaves out.
func TestQL59ForgesSharedPaths(t *testing.T) {
	f := &requiredForge{}
	fs, _, p := requiredRig(t, f, 1)
	p.ScopeSharedPaths = []string{"scripts/scenario-open.txt"}
	_, tg, err := fs.For(context.Background(), p, 7)
	if err != nil || !slices.Equal(tg.SharedPaths, p.ScopeSharedPaths) {
		t.Errorf("SharedPaths = %q, %v, want %q", tg.SharedPaths, err, p.ScopeSharedPaths)
	}
}

// see SCENARIOS VF-10, VF-31
func TestForgesVerifyRequired(t *testing.T) {
	tests := []struct {
		name    string
		verify  *config.VerifyRun
		files   []string
		ferr    error
		want    bool
		wantErr bool
	}{
		{"VF-31_no_verify_run_never_requires_one", nil, []string{"internal/a.go"}, nil, false, false},
		{"VF-10_a_file_matching_required_for_requires_one", &config.VerifyRun{RequiredFor: []string{requiredForGlob}},
			[]string{"README.md", "internal/a.go"}, nil, true, false},
		{"VF-10_no_file_matching_required_for_requires_none", &config.VerifyRun{RequiredFor: []string{requiredForGlob}},
			[]string{"README.md"}, nil, false, false},
		{"VF-10_unreadable_files_are_an_error_never_a_no", &config.VerifyRun{RequiredFor: []string{requiredForGlob}},
			nil, errors.New("boom"), false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &requiredForge{files: tt.files, ferr: tt.ferr}
			fs, _, p := requiredRig(t, f, 1)
			p.VerifyRun = tt.verify
			_, tg, err := fs.For(context.Background(), p, 7)
			if (err != nil) != tt.wantErr {
				t.Fatalf("For error = %v, want error %v", err, tt.wantErr)
			}
			if tg.VerifyRequired != tt.want {
				t.Errorf("VerifyRequired = %v, want %v", tg.VerifyRequired, tt.want)
			}
		})
	}
}

// fakeReservations answers PRReservations with task, numbers and err.
type fakeReservations struct {
	task    model.TaskID
	numbers map[string][]int
	err     error
}

func (f fakeReservations) PRReservations(context.Context, string, int) (model.TaskID, map[string][]int, error) {
	return f.task, f.numbers, f.err
}

// see SCENARIOS CH-53
func TestForgesReserved(t *testing.T) {
	ctx := context.Background()
	held := map[string][]int{`migrations/(\d{4})_`: {80}}
	t.Run("CH-53_the_target_carries_the_task's_numbers", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 1)
		p.ReserveNumbers = true
		fs.reservations = fakeReservations{task: "t1", numbers: held}
		_, tg, err := fs.For(ctx, p, 7)
		if diff := cmp.Diff(&gate.Reserved{Task: "t1", Numbers: held}, tg.Reserved); err != nil || diff != "" {
			t.Errorf("Reserved = %+v, %v (-want +got):\n%s", tg.Reserved, err, diff)
		}
	})
	t.Run("CH-53_off_or_a_PR_of_no_task_checks_nothing", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 2)
		fs.reservations = fakeReservations{task: "t1", numbers: held}
		if _, tg, err := fs.For(ctx, p, 7); err != nil || tg.Reserved != nil {
			t.Errorf("off: Reserved = %+v, %v; want nil", tg.Reserved, err)
		}
		p.ReserveNumbers = true
		fs.reservations = fakeReservations{}
		if _, tg, err := fs.For(ctx, p, 7); err != nil || tg.Reserved != nil {
			t.Errorf("no task: Reserved = %+v, %v; want nil", tg.Reserved, err)
		}
	})
	t.Run("CH-53_an_unreadable_store_is_an_error_never_a_target", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 1)
		p.ReserveNumbers = true
		fs.reservations = fakeReservations{err: errors.New("disk I/O error")}
		if _, _, err := fs.For(ctx, p, 7); err == nil {
			t.Error("For over an unreadable store: no error")
		}
	})
}

// fakeLearns answers PRLearnCause with cause and err.
type fakeLearns struct {
	cause    model.RedCause
	err      error
	labelled bool
	labelErr error
}

func (f fakeLearns) PRLearnLabelled(context.Context, string, int) (bool, error) {
	return f.labelled, f.labelErr
}

func (f fakeLearns) PRLearnCause(context.Context, string, int) (model.RedCause, error) {
	return f.cause, f.err
}

// see SCENARIOS LR-8
func TestForgesLearned(t *testing.T) {
	ctx := context.Background()
	t.Run("LR-8_the_target_carries_the_learn_cause", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 1)
		fs.learns = fakeLearns{cause: model.RedLint}
		if _, tg, err := fs.For(ctx, p, 7); err != nil || tg.Learned != string(model.RedLint) {
			t.Errorf("Learned = %q, %v; want lint", tg.Learned, err)
		}
	})
	t.Run("LR-8_a_PR_of_no_learn_task_checks_nothing", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 1)
		fs.learns = fakeLearns{}
		if _, tg, err := fs.For(ctx, p, 7); err != nil || tg.Learned != "" {
			t.Errorf("Learned = %q, %v; want none", tg.Learned, err)
		}
	})
	t.Run("LR-8_an_unreadable_store_is_an_error_never_a_target", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 1)
		fs.learns = fakeLearns{err: errors.New("disk I/O error")}
		if _, _, err := fs.For(ctx, p, 7); err == nil {
			t.Error("For over an unreadable store: no error")
		}
	})
}

// see SCENARIOS LR-24
func TestForgesLearnPR(t *testing.T) {
	ctx := context.Background()
	t.Run("LR-24_the_label_sets_LearnPR_without_a_learn_row", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 1)
		fs.learns = fakeLearns{labelled: true}
		if _, tg, err := fs.For(ctx, p, 7); err != nil || !tg.LearnPR || tg.Learned != "" {
			t.Errorf("LearnPR = %v, Learned = %q, %v; want true and none", tg.LearnPR, tg.Learned, err)
		}
	})
	t.Run("LR-24_a_PR_without_the_label_is_not_checked", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 1)
		fs.learns = fakeLearns{}
		if _, tg, err := fs.For(ctx, p, 7); err != nil || tg.LearnPR {
			t.Errorf("LearnPR = %v, %v; want false", tg.LearnPR, err)
		}
	})
	t.Run("LR-24_an_unreadable_label_is_an_error_never_a_target", func(t *testing.T) {
		fs, _, p := requiredRig(t, &requiredForge{}, 1)
		fs.learns = fakeLearns{labelErr: errors.New("disk I/O error")}
		if _, _, err := fs.For(ctx, p, 7); err == nil {
			t.Error("For over an unreadable store: no error")
		}
	})
}
