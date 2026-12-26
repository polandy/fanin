package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const stepTestName = "test"

// brokenOrderGit answers the history of a branch whose one commit changes source and tests together, not pushed.
type brokenOrderGit struct{}

func (brokenOrderGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	a := strings.Join(cmd.Argv, " ")
	switch {
	case strings.Contains(a, " log "):
		return runtime.Result{Stdout: []byte("\x1eaaaaaaaaaaaaaaaa\n\nMakefile\ntests/t.sh\n")}, nil
	case strings.Contains(a, "--abbrev-ref"):
		return runtime.Result{Stdout: []byte("feat/x\n")}, nil
	case strings.Contains(a, " diff "):
		return runtime.Result{Stdout: []byte("Makefile\x00tests/t.sh\x00")}, nil
	case strings.Contains(a, "--quiet"):
		return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 1}
	}
	return runtime.Result{}, nil
}

// TestFaninVerifyChecksTheTestFirstOrderVF63 covers SCENARIOS VF-63 and GD-14: fanin_verify's verifier has the
// check wired for the projects the review states an order for, and the push paths' verifier has none.
func TestFaninVerifyChecksTheTestFirstOrderVF63(t *testing.T) {
	const run, token = model.RunID("r1"), "run-token"
	for _, tt := range []struct {
		name     string
		forge    string
		skip     []string
		tool     bool
		wantStep string
	}{
		{name: "VF-63_a_github_project_fails_the_tool_and_not_the_push_paths", forge: "gh", tool: true, wantStep: verify.StepTestFirst},
		{name: "VF-63_the_push_paths_run_no_order_check", forge: "gh"},
		{name: "GD-14_a_project_on_another_forge_is_not_held_up", forge: "gt", tool: true},
		{name: "GD-14_a_project_without_a_forge_is_not_held_up", tool: true},
		{name: "VF-63_skip_paths_that_leave_a_file_out_still_fail_the_tool", forge: "gh", skip: []string{"docs/**"}, tool: true, wantStep: verify.StepTestFirst},
		{name: "GD-14_a_change_of_skip_paths_only_is_not_held_up", forge: "gh", skip: []string{"Makefile", "tests/**"}, tool: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			log := slog.New(slog.DiscardHandler)
			clk := clock.NewManual(t0)
			st := storetest.Open(t, clk)
			cfg := config.Config{Forges: map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}, "gt": {Kind: config.ForgeGitea}},
				Projects: []config.Project{{Name: project, Path: "/srv/src/alpha", WorktreeDir: thTrees, Forge: tt.forge,
					Base: baseBranch, Host: config.HostLocal, ReviewSkipPaths: tt.skip,
					Verify: []config.VerifyStep{{Name: stepTestName, Run: "make test"}}}}}
			if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "x", Prompt: "p", Shape: model.ShapePR}); err != nil {
					return err
				}
				return tx.CreateRun(ctx, model.Run{ID: run, TaskID: "t1", Number: 1, State: model.RunWorking, Token: token})
			}); err != nil {
				t.Fatal(err)
			}
			if err := st.RegisterResource(t.Context(), model.Resource{Kind: model.ResourceWorktree, Locator: thTree("t1"),
				Project: project, TaskID: "t1"}); err != nil {
				t.Fatal(err)
			}
			d := deps{clock: clk, runner: brokenOrderGit{}, drain: drain.New()}
			v, toolV, err := newVerifiers(cfg, report.New(st, clk, log), st, log, d)
			if err != nil {
				t.Fatal(err)
			}
			if tt.tool {
				v = toolV
			}
			res, err := v.Run(t.Context(), run, token)
			if err != nil || res.Step != tt.wantStep || (tt.wantStep == "" && res.Outcome != faninmcp.OutcomePass) {
				t.Fatalf("Run = %+v, %v; want step %q (pass when empty)", res, err, tt.wantStep)
			}
		})
	}
}

// TestTestFirstOfRefusesWhatItCannotReadVF63 covers SCENARIOS VF-63: an unconfigured forge and an invalid
// review_skip_paths pattern are errors, never a verdict.
func TestTestFirstOfRefusesWhatItCannotReadVF63(t *testing.T) {
	cfg := config.Config{Forges: map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}}}
	for name, p := range map[string]config.Project{
		"VF-63_an_unconfigured_forge":   {Name: project, Forge: pushUnknown, Base: baseBranch},
		"VF-63_an_invalid_skip_pattern": {Name: project, Forge: "gh", Base: baseBranch, ReviewSkipPaths: []string{"[a"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := testFirstOf(cfg)(t.Context(), brokenOrderGit{}, p, thTree("t1")); err == nil {
				t.Fatal("testFirstOf = nil error, want one")
			}
		})
	}
}
