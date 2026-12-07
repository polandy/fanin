package intake

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	projGH      = "alpha"
	oldBranch   = "feat/old"
	projGitea   = "beta"
	kindClaude  = "claude"
	modelOpus   = "opus"
	modelSonnet = "sonnet"
)

func testConfig() config.Config {
	return config.Config{
		Forges: map[string]config.Forge{
			"gh":    {Kind: config.ForgeGitHub},
			"gitea": {Kind: config.ForgeGitea},
		},
		WorkerKinds: map[string]config.WorkerKind{
			kindClaude:   {Runtime: config.RuntimeHerdr, Models: []string{modelOpus, modelSonnet}, DefaultModel: modelSonnet},
			KindOpencode: {Runtime: config.RuntimeHeadless},
		},
		Projects: []config.Project{
			{Name: projGH, Forge: "gh", WorkerKind: kindClaude},
			{Name: projGitea, Forge: "gitea", WorkerKind: kindClaude},
		},
	}
}

func newService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"),
		clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return New(testConfig(), st), st
}

func openTasks(t *testing.T, st *store.Store) []model.Task {
	t.Helper()
	ts, err := st.OpenTasks(context.Background())
	if err != nil {
		t.Fatalf("OpenTasks: %v", err)
	}
	return ts
}

func testPK6OwnerTaskIsMarked(t *testing.T) {
	svc, _ := newService(t)
	got, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "fix the build\nmore", Model: modelOpus})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if !got.OwnerTask || got.Shape != model.ShapePR || got.State != model.TaskQueued || got.OwnerModel != modelOpus ||
		got.Title != "fix the build" || got.Prompt != "fix the build\nmore" {
		t.Errorf("task = %+v; want a queued owner PR task titled by the first line", got)
	}
}

func testPK6AnalyzeMakesAnAnalysisTask(t *testing.T) {
	svc, _ := newService(t)
	got, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Analyze: "why is CI slow?"})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if !got.OwnerTask || got.Shape != model.ShapeAnalysis || got.Prompt != "why is CI slow?" {
		t.Errorf("task = %+v; want an owner task of shape analysis", got)
	}
}

func testPL1PlanMakesAPlanTask(t *testing.T) {
	svc, _ := newService(t)
	got, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Plan: "split the store\nby table"})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if !got.OwnerTask || got.Shape != model.ShapePlan || got.Prompt != "split the store\nby table" ||
		got.Title != "split the store" {
		t.Errorf("task = %+v; want an owner task of shape plan", got)
	}
}

func testPL1PlanUsageErrorsQueueNothing(t *testing.T) {
	tests := []struct {
		name string
		req  TaskRequest
	}{
		{"task and plan", TaskRequest{Project: projGH, Task: "a", Plan: "b"}},
		{"analyze and plan", TaskRequest{Project: projGH, Analyze: "a", Plan: "b"}},
		{"opencode plan", TaskRequest{Project: projGH, Plan: "b", Worker: KindOpencode}},
		{"plan with allowed_paths", TaskRequest{Project: projGH, Plan: "b", AllowedPaths: []string{"docs/**"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, st := newService(t)
			if _, err := svc.Enqueue(context.Background(), tt.req); !errors.Is(err, ErrInvalid) {
				t.Errorf("Enqueue err = %v; want ErrInvalid", err)
			}
			if n := len(openTasks(t, st)); n != 0 {
				t.Errorf("%d tasks queued; want none", n)
			}
		})
	}
}

func testPK7UsageErrorsQueueNothing(t *testing.T) {
	tests := []struct {
		name string
		req  TaskRequest
	}{
		{"task and analyze", TaskRequest{Project: projGH, Task: "a", Analyze: "b"}},
		{"neither task nor analyze", TaskRequest{Project: projGH}},
		{"opencode without task", TaskRequest{Project: projGH, Analyze: "b", Worker: KindOpencode}},
		{"unknown model", TaskRequest{Project: projGH, Task: "a", Model: "gpt-0"}},
		{"unknown worker", TaskRequest{Project: projGH, Task: "a", Worker: "nope"}},
		{"model for a kind without models", TaskRequest{Project: projGH, Task: "a", Worker: KindOpencode, Model: modelOpus}},
		{"unknown dependency", TaskRequest{Project: projGH, Task: "a", After: []model.TaskID{"ghost"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, st := newService(t)
			if _, err := svc.Enqueue(context.Background(), tt.req); !errors.Is(err, ErrInvalid) {
				t.Errorf("Enqueue err = %v; want ErrInvalid", err)
			}
			if n := len(openTasks(t, st)); n != 0 {
				t.Errorf("%d tasks queued; want none", n)
			}
		})
	}
}

func testIntakeUnknownProject(t *testing.T) {
	svc, _ := newService(t)
	if _, err := svc.Enqueue(context.Background(), TaskRequest{Project: "nope", Task: "a"}); !errors.Is(err, ErrUnknownProject) {
		t.Errorf("Enqueue err = %v; want ErrUnknownProject", err)
	}
}

func testSP9OpencodeOnlyForGitHubTasks(t *testing.T) {
	tests := []struct {
		name    string
		req     TaskRequest
		wantErr bool
	}{
		{"github task", TaskRequest{Project: projGH, Task: "a", Worker: KindOpencode}, false},
		{"gitea task", TaskRequest{Project: projGitea, Task: "a", Worker: KindOpencode}, true},
		{"github analysis", TaskRequest{Project: projGH, Analyze: "a", Worker: KindOpencode}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _ := newService(t)
			got, err := svc.Enqueue(context.Background(), tt.req)
			if tt.wantErr != errors.Is(err, ErrInvalid) {
				t.Fatalf("Enqueue err = %v; want refusal %v", err, tt.wantErr)
			}
			if !tt.wantErr && got.WorkerKind != KindOpencode {
				t.Errorf("worker kind = %q, want %q", got.WorkerKind, KindOpencode)
			}
		})
	}
}

const chainFile = "# first batch\nopus|do one\n\nsonnet|do two\n"

func testCH1ChainFileBecomesAfterChain(t *testing.T) {
	svc, st := newService(t)
	reqs, err := ChainRequests(projGH, "batch.chain", strings.NewReader(chainFile))
	if err != nil {
		t.Fatalf("ChainRequests: %v", err)
	}
	added, skipped, err := Import(context.Background(), svc, reqs)
	if err != nil || added != 2 || skipped != 0 {
		t.Fatalf("Import = %d, %d, %v; want 2, 0, nil", added, skipped, err)
	}
	ts := openTasks(t, st)
	if len(ts) != 2 {
		t.Fatalf("%d tasks, want 2", len(ts))
	}
	if ts[0].ID != "alpha-batch-2" || ts[1].ID != "alpha-batch-4" {
		t.Errorf("ids = %s, %s; want the line numbers 2 and 4 counted over comment and blank lines", ts[0].ID, ts[1].ID)
	}
	if diff := cmp.Diff([]model.TaskID{"alpha-batch-2"}, ts[1].After); diff != "" || ts[0].After != nil {
		t.Errorf("after chain (-want +got):\n%s", diff)
	}
	if !ts[0].OwnerTask || ts[0].OwnerModel != modelOpus || ts[1].OwnerModel != modelSonnet || ts[0].Prompt != "do one" {
		t.Errorf("tasks = %+v", ts)
	}
}

func testCH1ReimportOfAChangedFileAddsOnlyNew(t *testing.T) {
	svc, st := newService(t)
	ctx := context.Background()
	for i, file := range []string{chainFile, chainFile + "# tail\nopus|do three\n"} {
		reqs, err := ChainRequests(projGH, "batch.chain", strings.NewReader(file))
		if err != nil {
			t.Fatalf("ChainRequests: %v", err)
		}
		added, skipped, err := Import(ctx, svc, reqs)
		wantAdded, wantSkipped := []int{2, 1}[i], []int{0, 2}[i]
		if err != nil || added != wantAdded || skipped != wantSkipped {
			t.Fatalf("import %d = %d, %d, %v; want %d, %d, nil", i, added, skipped, err, wantAdded, wantSkipped)
		}
	}
	ts := openTasks(t, st)
	if len(ts) != 3 || ts[2].ID != "alpha-batch-6" || len(ts[2].After) != 1 || ts[2].After[0] != "alpha-batch-4" {
		t.Errorf("tasks = %+v; want a third task after the second", ts)
	}
}

func testCH1MalformedChainLineNamesLine(t *testing.T) {
	_, err := ChainRequests(projGH, "batch.chain", strings.NewReader("opus|ok\nno separator here\n"))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("err = %v; want ErrInvalid naming line 2", err)
	}
}

func testSC1AllowedPathsAreStored(t *testing.T) {
	svc, _ := newService(t)
	paths := []string{"internal/scope/", "docs/**"}
	got, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "a", AllowedPaths: paths})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if diff := cmp.Diff(paths, got.AllowedPaths); diff != "" {
		t.Errorf("allowed paths -want +got:\n%s", diff)
	}
}

func testSC1BadAllowedPathsQueueNothing(t *testing.T) {
	for _, paths := range [][]string{{"/etc"}, {"../x"}, {"C:/x"}, {`\\host\share`}, {"a\nb"},
		strings.Split(strings.Repeat("a,", 20)+"a", ",")} {
		t.Run(strings.Join(paths, ","), func(t *testing.T) {
			svc, st := newService(t)
			_, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "a", AllowedPaths: paths})
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("Enqueue err = %v; want ErrInvalid", err)
			}
			if n := len(openTasks(t, st)); n != 0 {
				t.Errorf("%d tasks queued; want none", n)
			}
		})
	}
}

func testSP17BranchAndPR(t *testing.T) {
	svc, _ := newService(t)
	got, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "a", Branch: oldBranch, PR: 41})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if got.Branch != oldBranch || got.PR != 41 {
		t.Errorf("task branch, pr = %q, %d; want feat/old, 41", got.Branch, got.PR)
	}
	for name, req := range map[string]TaskRequest{
		"a pr without a branch":      {Project: projGH, Task: "a", PR: 41},
		"a branch on an analysis":    {Project: projGH, Analyze: "a", Branch: oldBranch},
		"a branch on a plan":         {Project: projGH, Plan: "a", Branch: oldBranch},
		"a branch with a space":      {Project: projGH, Task: "a", Branch: "feat/old one"},
		"a branch that is an option": {Project: projGH, Task: "a", Branch: "-D"},
		"a negative pr":              {Project: projGH, Task: "a", Branch: oldBranch, PR: -1},
	} {
		t.Run(name, func(t *testing.T) {
			svc, st := newService(t)
			if _, err := svc.Enqueue(context.Background(), req); !errors.Is(err, ErrInvalid) {
				t.Errorf("Enqueue err = %v; want ErrInvalid", err)
			}
			if n := len(openTasks(t, st)); n != 0 {
				t.Errorf("%d tasks queued; want none", n)
			}
		})
	}
}

func TestIntake(t *testing.T) {
	t.Run("SP-17_branch_and_pr_continue_a_pushed_branch", testSP17BranchAndPR)
	t.Run("PK-6_owner_task_is_marked", testPK6OwnerTaskIsMarked)
	t.Run("PK-6_analyze_makes_an_analysis_task", testPK6AnalyzeMakesAnAnalysisTask)
	t.Run("PK-7_usage_errors_queue_nothing", testPK7UsageErrorsQueueNothing)
	t.Run("PL-1_plan_makes_a_plan_task", testPL1PlanMakesAPlanTask)
	t.Run("PL-1_plan_usage_errors_queue_nothing", testPL1PlanUsageErrorsQueueNothing)
	t.Run("unknown_project", testIntakeUnknownProject)
	t.Run("SP-9_opencode_only_for_github_tasks", testSP9OpencodeOnlyForGitHubTasks)
	t.Run("CH-1_chain_file_becomes_after_chain", testCH1ChainFileBecomesAfterChain)
	t.Run("CH-1_reimport_of_a_changed_file_adds_only_new", testCH1ReimportOfAChangedFileAddsOnlyNew)
	t.Run("CH-1_malformed_chain_line_names_the_line", testCH1MalformedChainLineNamesLine)
	t.Run("SC-1_allowed_paths_are_stored", testSC1AllowedPathsAreStored)
	t.Run("SC-1_bad_allowed_paths_queue_nothing", testSC1BadAllowedPathsQueueNothing)
	t.Run("CH-6_priority_is_stored_and_defaults_to_normal", testCH6PriorityIsStored)
	t.Run("CH-6_unknown_priority_queues_nothing", testCH6UnknownPriorityQueuesNothing)
	t.Run("CH-7_a_task_for_an_open_pr_defaults_to_high", testCH7OpenPRDefaultsToHigh)
	t.Run("CH-8_fix_for_a_task_marks_the_fix_lane_and_waits_the_target", testCH8FixForTask)
	t.Run("CH-8_fix_for_an_unknown_target_queues_nothing", testCH8FixForUnknown)
	t.Run("CH-39_fix_for_naming_an_open_lane_tasks_file_is_a_duplicate_until_forced", testCH38FixForDuplicate)
	t.Run("IN-6_a_text_naming_an_open_task_without_after_is_refused", testIN6NamedOpenPredecessor)
	t.Run("GH-32_a_second_fix_of_the_same_red_check_is_refused_with_a_pointer", testGH32DuplicateFix)
}

func testGH32DuplicateFix(t *testing.T) {
	svc, st := newService(t)
	ctx := context.Background()
	const redTitle = "fix red CI on main: build"
	auto, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: redTitle + "\n\nfanind's own fix"})
	if err != nil {
		t.Fatalf("Enqueue auto fix: %v", err)
	}
	_, err = svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: redTitle + "\n\nby hand"})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), string(auto.ID)) {
		t.Errorf("err = %v; want ErrInvalid pointing at %s", err, auto.ID)
	}
	other, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "fix red CI on main: lint"})
	if err != nil {
		t.Errorf("fix of another check: %v; want it queued", err)
	}
	if got := openTasks(t, st); len(got) != 2 {
		t.Errorf("tasks = %v; want %s and %s only", got, auto.ID, other.ID)
	}
}

func testCH8FixForTask(t *testing.T) {
	svc, st := newService(t)
	ctx := context.Background()
	target, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "red pr"})
	if err != nil {
		t.Fatalf("Enqueue target: %v", err)
	}
	fix, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "fix main", FixFor: string(target.ID)})
	if err != nil {
		t.Fatalf("Enqueue fix: %v", err)
	}
	if !fix.FixLane {
		t.Errorf("fix = %+v; want it marked as fix lane", fix)
	}
	waiters, err := st.FixWaiters(ctx, fix.ID)
	if err != nil || len(waiters) != 1 || waiters[0] != target.ID {
		t.Errorf("waiters of %s = %v, %v; want [%s]", fix.ID, waiters, err, target.ID)
	}
	plain, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "other"})
	if err != nil || plain.FixLane {
		t.Errorf("plain = %+v, %v; want no fix lane mark", plain, err)
	}
}

func testCH38FixForDuplicate(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()
	target, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "red pr"})
	if err != nil {
		t.Fatalf("Enqueue target: %v", err)
	}
	first, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "fix TestHang in pkg/x/x_test.go",
		FixFor: string(target.ID)})
	if err != nil || !first.FixLane || first.DuplicateOf != "" {
		t.Fatalf("first = %+v, %v; want a lane task", first, err)
	}
	dup, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "again pkg/x/x_test.go", FixFor: string(target.ID)})
	if err != nil || dup.FixLane || dup.DuplicateOf != first.ID {
		t.Fatalf("dup = %+v, %v; want a duplicate of %s outside the lane", dup, err, first.ID)
	}
	forced, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "and again pkg/x/x_test.go",
		FixFor: string(target.ID), Force: true})
	if err != nil || !forced.FixLane || forced.DuplicateOf != "" {
		t.Errorf("forced = %+v, %v; want a lane task", forced, err)
	}
}

func testCH8FixForUnknown(t *testing.T) {
	svc, st := newService(t)
	_, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "fix", FixFor: "no-such-target"})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "no-such-target") {
		t.Errorf("err = %v; want ErrInvalid naming the target", err)
	}
	if got := openTasks(t, st); len(got) != 0 {
		t.Errorf("tasks = %v; want none queued", got)
	}
}

func testCH6PriorityIsStored(t *testing.T) {
	for _, tc := range []struct {
		in, want model.Priority
	}{
		{"", model.PriorityNormal},
		{model.PriorityNormal, model.PriorityNormal},
		{model.PriorityHigh, model.PriorityHigh},
	} {
		svc, _ := newService(t)
		got, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "a", Priority: tc.in})
		if err != nil {
			t.Fatalf("Enqueue %q: %v", tc.in, err)
		}
		if got.Priority != tc.want {
			t.Errorf("priority of %q = %q; want %q", tc.in, got.Priority, tc.want)
		}
	}
}

func testCH6UnknownPriorityQueuesNothing(t *testing.T) {
	svc, st := newService(t)
	_, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "a", Priority: "urgent"})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "urgent") {
		t.Errorf("Enqueue err = %v; want ErrInvalid naming the priority", err)
	}
	if n := len(openTasks(t, st)); n != 0 {
		t.Errorf("%d tasks queued; want none", n)
	}
}

func testCH7OpenPRDefaultsToHigh(t *testing.T) {
	for _, tc := range []struct {
		name   string
		branch string
		pr     int
		in     model.Priority
		want   model.Priority
	}{
		{"pr", oldBranch, 41, "", model.PriorityHigh},
		{"pr_named_normal", oldBranch, 41, model.PriorityNormal, model.PriorityNormal},
		{"branch_only", oldBranch, 0, "", model.PriorityNormal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newService(t)
			got, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "a", Branch: tc.branch,
				PR: tc.pr, Priority: tc.in})
			if err != nil {
				t.Fatalf("Enqueue: %v", err)
			}
			if got.Priority != tc.want {
				t.Errorf("priority = %q; want %q", got.Priority, tc.want)
			}
		})
	}
}

// see SCENARIOS SC-13
func TestEnqueueBracketScopeSC13(t *testing.T) {
	const file = "src/routes/(app)/contacts/[id]/+page.svelte"
	cfg := testConfig()
	cfg.Projects[0].Host = config.HostLocal
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"),
		clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := New(cfg, st).WithTracked(func(context.Context, config.Project) ([]string, error) {
		return []string{file, "README.md"}, nil
	})
	add := func(glob string) error {
		_, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Task: "fix " + glob, Model: modelOpus,
			AllowedPaths: []string{glob}})
		return err
	}
	err = add("src/routes/(app)/contacts/[id]/**")
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `src/routes/(app)/contacts/\[id\]/**`) {
		t.Fatalf("unescaped: err = %v; want ErrInvalid showing the escaped form", err)
	}
	for _, ok := range []string{`src/routes/(app)/contacts/\[id\]/**`, "internal/**", "README.md"} {
		if err := add(ok); err != nil {
			t.Errorf("Enqueue(%q) = %v; want nil", ok, err)
		}
	}
}

func testIN6NamedOpenPredecessor(t *testing.T) {
	svc, st := newService(t)
	ctx := context.Background()
	first, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "feat(tui): skeleton"})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	text := "feat(tui): slice 2\n\nNeeds slice 1 (feat(tui): skeleton) on main."
	_, err = svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: text})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), string(first.ID)) || !strings.Contains(err.Error(), "--after") {
		t.Fatalf("Enqueue without after = %v, want ErrInvalid naming %s and --after", err, first.ID)
	}
	if n := len(openTasks(t, st)); n != 1 {
		t.Errorf("open tasks = %d, want 1: a refused add queues nothing", n)
	}
	got, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: text, After: []model.TaskID{first.ID}})
	if err != nil {
		t.Fatalf("Enqueue with after: %v", err)
	}
	if diff := cmp.Diff([]model.TaskID{first.ID}, got.After); diff != "" {
		t.Errorf("after mismatch (-want +got):\n%s", diff)
	}
	if _, err := svc.Enqueue(ctx, TaskRequest{Project: projGitea, Task: text}); err != nil {
		t.Errorf("Enqueue in another project = %v, want queued: only the same project's open tasks count", err)
	}
}
