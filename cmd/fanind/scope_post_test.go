package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	adrSeries = `adr/(\d{4})-`
	adrOld    = "docs/dev/adr/0027-x.md"
	adrNew    = "docs/dev/adr/0028-x.md"
	ghDiff    = "diff"
	headSHA   = "abc123"
	stepTest  = "test"
	alphaPath = "/srv/src/alpha"
)

// see SCENARIOS CH-106
func TestRenumberFactsCH106(t *testing.T) {
	p := config.Project{Name: project, ReserveNumbers: true}
	task := model.Task{ID: "t1", AllowedPaths: []string{adrOld}}
	renamed := []forge.FilePatch{{Path: adrNew, From: adrOld}}
	tests := []struct {
		name string
		res  fakeReservations
		rest []string
	}{
		{"CH-106_the_PR's_task_holds_the_number", fakeReservations{task: "t1",
			numbers: map[string][]int{adrSeries: {28}}}, nil},
		{"CH-107_another_task_holds_it", fakeReservations{task: "t2",
			numbers: map[string][]int{adrSeries: {28}}}, []string{adrNew}},
		{"CH-107_the_task_holds_another_number", fakeReservations{task: "t1",
			numbers: map[string][]int{adrSeries: {29}}}, []string{adrNew}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			t.Cleanup(r.Done)
			expectAtHead(r, "", adrOld, false)
			f := &forges{runner: r, reservations: tt.res}
			facts, err := f.renumberFacts(t.Context(), p, 7, headSHA, task, scope.Facts{Allowed: task.AllowedPaths})
			if err != nil {
				t.Fatalf("renumberFacts = %v", err)
			}
			rest, _, err := scope.Resolve(facts, []string{adrNew}, renamed)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff(tt.rest, rest); diff != "" {
				t.Fatalf("rest -want +got:\n%s", diff)
			}
		})
	}
	t.Run("CH-106_without_reserve_numbers_the_rule_is_off", func(t *testing.T) {
		f := &forges{reservations: fakeReservations{task: "t1"}}
		facts, err := f.renumberFacts(t.Context(), config.Project{Name: project}, 7, headSHA, task, scope.Facts{})
		if err != nil || facts.Series != nil || facts.Reserved != nil {
			t.Fatalf("renumberFacts = %+v, %v, want the facts unchanged", facts, err)
		}
	})
}

// see SCENARIOS CH-109
func TestRenumberFactsCH109(t *testing.T) {
	errDisk := errors.New("disk I/O error")
	task := model.Task{ID: "t1", AllowedPaths: []string{adrOld}}
	r := testutil.NewRecordingRunner(t)
	t.Cleanup(r.Done)
	expectAtHead(r, "", adrOld, false)
	f := &forges{runner: r, reservations: fakeReservations{err: errDisk}}
	p := config.Project{Name: project, ReserveNumbers: true}
	facts, err := f.renumberFacts(t.Context(), p, 7, headSHA, task, scope.Facts{Allowed: task.AllowedPaths})
	if err != nil {
		t.Fatalf("renumberFacts = %v", err)
	}
	if _, _, err := scope.Resolve(facts, []string{adrNew}, []forge.FilePatch{{Path: adrNew, From: adrOld}}); !errors.Is(
		err, errDisk) {
		t.Fatalf("Resolve = %v, want %v", err, errDisk)
	}
	p.ClashSeries = []string{"no-group"}
	if _, err := f.renumberFacts(t.Context(), p, 7, headSHA, task, scope.Facts{}); err == nil {
		t.Fatal("renumberFacts accepted a series without a capture group")
	}
}

// renameDiff is the gh pr diff answer of a PR that renames adrOld to adrNew.
const renameDiff = "diff --git a/" + adrOld + " b/" + adrNew + "\nsimilarity index 96%\nrename from " + adrOld +
	"\nrename to " + adrNew + "\n"

// see SCENARIOS CH-106
func TestPostScopeRenumberedCH106(t *testing.T) {
	for _, tc := range []struct {
		name  string
		held  []int
		state forge.StatusState
	}{
		{"CH-106_fanin_scope_is_green_for_the_reserved_number", []int{28}, forge.StatusSuccess},
		{"CH-107_fanin_scope_is_red_for_another_number", []int{29}, forge.StatusFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, cfg, r, err := forgeSeam(t, faninConfig(t), nil)
			if err != nil {
				t.Fatal(err)
			}
			f.reservations = fakeReservations{task: "t1", numbers: map[string][]int{adrSeries: tc.held}}
			p := betaOf(t, cfg)
			p.ReserveNumbers = true
			r.Expect(originArgv, origin)
			r.Expect(viewArgv, testutil.Reply{Stdout: ghView("SUCCESS")})
			r.Expect([]string{"gh", ghAPI, "repos/" + ghRepo + "/compare/main...abc123"}, testutil.Reply{
				Stdout: `{"merge_base_commit":{"sha":"base1"},"files":[{"filename":"` + adrNew + `","status":"renamed"}]}`})
			r.Expect([]string{"gh", "pr", ghDiff, "7", ghRepoFlag, ghRepo}, testutil.Reply{Stdout: renameDiff})
			dir, err := f.originDir(p)
			if err != nil {
				t.Fatal(err)
			}
			expectAtHead(r, dir, adrOld, false)
			desc := scope.DescriptionInside + "; " + scope.DescriptionImplied + adrNew
			if tc.state == forge.StatusFailure {
				desc = scope.DescriptionOutside + adrNew
			}
			r.Expect([]string{"gh", ghAPI, "--method", "POST", "repos/" + ghRepo + "/statuses/abc123", "-f",
				"state=" + string(tc.state), "-f", "context=" + scope.Context, "-f", "description=" + desc},
				testutil.Reply{})
			v, err := f.PostScope(t.Context(), p, ghPRNumber, "abc123", model.Task{ID: "t1", AllowedPaths: []string{adrOld}})
			if err != nil || v.State != tc.state {
				t.Fatalf("PostScope = %+v, %v, want %s", v, err, tc.state)
			}
		})
	}
}

// renumberGit answers the scope diffs of a branch that renamed adrOld to adrNew; every other command passes.
type renumberGit struct{}

func (renumberGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	argv := strings.Join(cmd.Argv, " ")
	switch {
	case strings.HasPrefix(argv, "git diff --name-only"):
		return runtime.Result{Stdout: []byte(adrOld + "\x00" + adrNew + "\x00")}, nil
	case strings.HasPrefix(argv, "git diff --no-renames -U0"):
		return runtime.Result{Stdout: []byte("diff --git a/" + adrNew + " b/" + adrNew + "\nnew file mode 100644\n" +
			"--- /dev/null\n+++ b/" + adrNew + "\n@@ -0,0 +1 @@\n+# 0028\n")}, nil
	case strings.HasPrefix(argv, "git diff -M --name-status"):
		return runtime.Result{Stdout: []byte("R096\x00" + adrOld + "\x00" + adrNew + "\x00")}, nil
	}
	return runtime.Result{}, nil
}

// TestNewVerifierRenumberedCH106: the verifier fanind wires reads the task's reserved numbers from the store, so
// fanin_verify and the push guard pass a file renamed to a held number (SCENARIOS CH-106).
func TestNewVerifierRenumberedCH106(t *testing.T) {
	const (
		run   = model.RunID("r1")
		token = "run-token"
	)
	log := slog.New(slog.DiscardHandler)
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	cfg := config.Config{Projects: []config.Project{{Name: project, Path: alphaPath, WorktreeDir: thTrees,
		Base: baseBranch, Host: config.HostLocal, ReserveNumbers: true,
		Verify: []config.VerifyStep{{Name: stepTest, Run: "make " + stepTest}}}}}
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "x", Prompt: "p",
			Shape: model.ShapePR, AllowedPaths: []string{adrOld}}); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: "t1", Number: 1, State: model.RunWorking,
			Token: token}); err != nil {
			return err
		}
		_, err := tx.ReserveNumber(ctx, project, adrSeries, "t1", 27)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterResource(t.Context(), model.Resource{Kind: model.ResourceWorktree, Locator: thTree("t1"),
		Project: project, TaskID: "t1"}); err != nil {
		t.Fatal(err)
	}
	v, err := newVerifier(cfg, report.New(st, clk, log), st, log, deps{clock: clk, runner: renumberGit{},
		drain: drain.New()})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := v.Run(t.Context(), run, token); err != nil || res.Outcome != faninmcp.OutcomePass {
		t.Fatalf("Run = %+v, %v; want a pass for %s renamed to the held number", res, err, adrNew)
	}
}

// expectAtHead scripts the head-tree lookup of path in dir: the head commit is there and lists path when present.
func expectAtHead(r *testutil.RecordingRunner, dir, path string, present bool) {
	r.Expect([]string{gitBin, "-C", dir, gitCatFile, "-e", headSHA + "^{commit}"}, testutil.Reply{})
	out := ""
	if present {
		out = path + "\x00"
	}
	r.Expect([]string{gitBin, "-C", dir, gitLsTree, "-z", nameOnlyFlag, headSHA, "--", path},
		testutil.Reply{Stdout: out})
}

// see SCENARIOS CH-108
func TestRenumberFactsAtHeadCH108(t *testing.T) {
	p := config.Project{Name: project, ReserveNumbers: true, Path: alphaPath, Base: baseBranch,
		Host: config.HostLocal}
	task := model.Task{ID: "t1", AllowedPaths: []string{adrOld}}
	added := []forge.FilePatch{{Path: adrNew, Added: true}}
	moved := []forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrOld, Deleted: true}}
	hasCommit := []string{gitBin, "-C", p.Path, gitCatFile, "-e", headSHA + "^{commit}"}
	fetch := []string{gitBin, "-C", p.Path, gitFetch, hgQuiet, "--no-tags", "--no-write-fetch-head", mirrorRemote,
		headSHA}
	lsTree := []string{gitBin, "-C", p.Path, gitLsTree, "-z", nameOnlyFlag, headSHA, "--", adrOld}
	inTree := testutil.Reply{Stdout: adrOld + "\x00"}
	missing := testutil.Reply{ExitCode: 1, Stderr: "fatal: Not a valid object name"}
	type call struct {
		argv  []string
		reply testutil.Reply
	}
	for _, tc := range []struct {
		name    string
		patches []forge.FilePatch
		calls   []call
		rest    []string
		wantErr bool
	}{
		{"CH-106_the_old_file_is_not_in_the_head_tree", moved, []call{{hasCommit, testutil.Reply{}}, {lsTree, testutil.Reply{}}},
			nil, false},
		// The diff neither deletes nor renames the old file: it is not gone and no tree is read.
		{"CH-108_B_main_deleted_the_old_file_after_the_branch_point", added, nil, []string{adrNew}, false},
		{"CH-108_B_a_stale_base_ref_lacks_the_old_file", added, nil, []string{adrNew}, false},
		{"CH-108_B_an_old_file_that_never_existed", added, nil, []string{adrNew}, false},
		{"CH-108_B_the_judged_head_still_has_the_old_file", moved,
			[]call{{hasCommit, testutil.Reply{}}, {lsTree, inTree}}, []string{adrNew}, false},
		{"CH-106_a_head_missing_here_is_fetched_from_origin", moved,
			[]call{{hasCommit, missing}, {fetch, testutil.Reply{}}, {lsTree, testutil.Reply{}}}, nil, false},
		{"CH-109_a_head_origin_cannot_give_fails_closed", moved,
			[]call{{hasCommit, missing}, {fetch, testutil.Reply{ExitCode: 128, Stderr: "fatal: remote error"}}}, nil, true},
		{"CH-109_an_unreadable_head_tree_fails_closed", moved,
			[]call{{hasCommit, testutil.Reply{}}, {lsTree, testutil.Reply{ExitCode: 128, Stderr: notARepo}}}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			t.Cleanup(r.Done)
			for _, c := range tc.calls {
				r.Expect(c.argv, c.reply)
			}
			f := &forges{runner: r, reservations: fakeReservations{task: "t1",
				numbers: map[string][]int{adrSeries: {28}}}}
			stale := func(string) ([]byte, error) { return nil, fs.ErrNotExist }
			facts, err := f.renumberFacts(t.Context(), p, 7, headSHA, task, scope.Facts{Allowed: task.AllowedPaths,
				Read: stale})
			if err != nil {
				t.Fatalf("renumberFacts = %v", err)
			}
			rest, _, err := scope.Resolve(facts, []string{adrNew}, tc.patches)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Resolve = %v, want error %v", err, tc.wantErr)
			}
			if diff := cmp.Diff(tc.rest, rest); !tc.wantErr && diff != "" {
				t.Fatalf("rest -want +got:\n%s", diff)
			}
		})
	}
	t.Run("CH-109_a_remote_project_without_a_mirror_is_an_error", func(t *testing.T) {
		f := &forges{reservations: fakeReservations{task: "t1"}}
		remote := p
		remote.Host = hostNUC
		if _, err := f.renumberFacts(t.Context(), remote, 7, headSHA, task, scope.Facts{}); err == nil {
			t.Fatal("renumberFacts found a head tree without a mirror")
		}
	})
}

// see SCENARIOS CH-108
func TestRenumberFactsGlobCH108(t *testing.T) {
	const series = `migrations/(\d{4})_`
	for _, tc := range []struct{ name, old, target string }{
		{"CH-108_A_a_bracket_glob_entry_is_no_literal_source", "migrations/0027_[ab].sql", "migrations/0028_[ab].sql"},
		{"CH-108_A_a_star_glob_entry_is_no_literal_source", "migrations/0027_*.sql", "migrations/0028_*.sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &forges{runner: renumberGit{}, reservations: fakeReservations{task: "t1",
				numbers: map[string][]int{series: {28}}}}
			p := config.Project{Name: project, ReserveNumbers: true, Path: alphaPath, Base: baseBranch,
				Host: config.HostLocal}
			task := model.Task{ID: "t1", AllowedPaths: []string{tc.old}}
			facts, err := f.renumberFacts(t.Context(), p, 7, headSHA, task, scope.Facts{Allowed: task.AllowedPaths})
			if err != nil {
				t.Fatalf("renumberFacts = %v", err)
			}
			rest, _, err := scope.Resolve(facts, []string{tc.target}, []forge.FilePatch{{Path: tc.target, From: tc.old}})
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff([]string{tc.target}, rest); diff != "" {
				t.Fatalf("rest -want +got:\n%s", diff)
			}
		})
	}
}
