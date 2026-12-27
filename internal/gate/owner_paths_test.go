package gate_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/scope"
)

const (
	ownerList = ".fanin/owner-paths"
	gateGo    = "internal/gate/gate.go"
)

// fileForge is a fakeForge that also reads repo files at a ref.
type fileForge struct {
	*fakeForge
	contents map[string]string
	err      error
	refs     []string
}

func (f *fileForge) File(_ context.Context, gotRepo, ref, p string) ([]byte, error) {
	f.refs = append(f.refs, ref)
	if f.err != nil {
		return nil, f.err
	}
	body, ok := f.contents[p]
	if !ok || gotRepo != repo {
		return nil, forge.ErrNotFound
	}
	return []byte(body), nil
}

// ownerPatchForge is a fileForge that also reads patches.
type ownerPatchForge struct {
	*fileForge
	patches  []forge.FilePatch
	patchErr error
}

func (f *ownerPatchForge) Patches(context.Context, string, int) ([]forge.FilePatch, error) {
	return f.patches, f.patchErr
}

func ownerTarget(t gate.Target) gate.Target {
	t.OwnerPathsFile = ownerList
	return t
}

func listing(body string) map[string]string { return map[string]string{ownerList: body} }

const fullList = "# fanind's guard code\ninternal/gate/\n\ninternal/scope/**\n"

func readOwner(t *testing.T, ff *fileForge, tg gate.Target) gate.Result {
	t.Helper()
	got, err := gate.Read(context.Background(), ff, tg)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestQL16OwnerPathsNeedGo: a green PR that changes a listed path, or the list itself, is RED with cause owner on
// both forges; the list is read from the base branch.
func TestQL16OwnerPathsNeedGo(t *testing.T) {
	tests := []struct {
		name   string
		files  []string
		reason string
	}{
		{"guard_code", []string{mainGo, gateGo}, "changes owner paths: " + gateGo},
		{"the_list_itself", []string{ownerList}, "changes owner paths: " + ownerList},
		{"several", []string{gateGo, "internal/scope/widen.go"}, "changes owner paths: " + gateGo + ", internal/scope/widen.go"},
	}
	forges := map[string]struct {
		pr     forge.PR
		target gate.Target
	}{
		forgeGH: {openPR(), githubTarget()},
		forgeGT: {openPR(check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, "")), giteaTarget()},
	}
	for fname, fg := range forges {
		for _, tc := range tests {
			t.Run(fname+"_"+tc.name, func(t *testing.T) {
				ff := &fileForge{fakeForge: answer(fg.pr), contents: listing(fullList)}
				ff.files = tc.files
				got := readOwner(t, ff, ownerTarget(fg.target))
				want := redAt(gate.CauseOwner, tc.reason, gate.OwnerPathsNeedGo)
				if diff := cmp.Diff(want, got); diff != "" {
					t.Fatalf("verdict (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff([]string{base}, ff.refs); diff != "" {
					t.Errorf("list read at refs (-want +got):\n%s", diff)
				}
			})
		}
	}
}

// TestQL16OwnerPathsWithALoosening: a PR on an owner path that also loosens a guard names both, so the owner's go covers
// what it was asked for.
func TestQL16OwnerPathsWithALoosening(t *testing.T) {
	tg := ownerTarget(githubTarget())
	tg.GuardPaths = []string{guardFile}
	newForge := func() *ownerPatchForge {
		ff := answer(openPR())
		ff.files = []string{gateGo, guardFile}
		return &ownerPatchForge{fileForge: &fileForge{fakeForge: ff, contents: listing(fullList)},
			patches: onePatch(guardFile, baselineUp)}
	}
	t.Run("MG-43_both_are_named", func(t *testing.T) {
		got, err := gate.Read(context.Background(), newForge(), tg)
		if err != nil || got.Verdict != gate.Red || got.Cause != gate.CauseOwner || got.Head == "" {
			t.Fatalf("Read = %+v, %v; want RED owner with its head", got, err)
		}
		text := strings.Join(got.Reasons, "; ")
		for _, want := range []string{"changes owner paths: " + gateGo, gate.OwnerPathsNeedGo, "guarded file " + guardFile,
			gate.GuardNeedsGo} {
			if !strings.Contains(text, want) {
				t.Errorf("reasons %q do not name %q", text, want)
			}
		}
	})
	t.Run("MG-43_an_unreadable_diff_is_an_error", func(t *testing.T) {
		f := newForge()
		f.patchErr = forge.ErrNetwork
		if _, err := gate.Read(context.Background(), f, tg); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
}

// TestQL16OwnerPathsPass: a PR outside the list, a PR with the owner's go and a project without a list stay green.
func TestQL16OwnerPathsPass(t *testing.T) {
	tests := []struct {
		name  string
		tg    func(gate.Target) gate.Target
		reads bool
	}{
		{"outside_the_list", ownerTarget, true},
		{"owner_go", func(t gate.Target) gate.Target { t = ownerTarget(t); t.GuardGo = true; return t }, false},
		{"no_list_configured", func(t gate.Target) gate.Target { return t }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ff := &fileForge{fakeForge: answer(openPR()), contents: listing(fullList)}
			ff.files = []string{mainGo, "docs/user/manual.md"}
			if tc.name != "outside_the_list" {
				ff.files = []string{gateGo}
			}
			got := readOwner(t, ff, tc.tg(githubTarget()))
			if !got.Verdict.IsGreen() {
				t.Fatalf("Read = %v; want green", got)
			}
			if (len(ff.refs) > 0) != tc.reads {
				t.Errorf("list reads = %d, want reads=%v", len(ff.refs), tc.reads)
			}
		})
	}
}

// TestQL16OwnerPathsFailClosed: a missing, invalid or unreadable list never lets the PR merge on its own.
func TestQL16OwnerPathsFailClosed(t *testing.T) {
	needsGo := []struct {
		name, reason string
		files        map[string]string
	}{
		{"missing", "owner path list " + ownerList + " not found on " + base, map[string]string{}},
		{"invalid_glob", "owner path list " + ownerList + " on " + base + " line 2: entry \"[\" is no valid glob", listing("ok/\n[\n")},
		{"absolute_entry", "owner path list " + ownerList + " on " + base + " line 1: entry \"/etc\" is absolute", listing("/etc\n")},
	}
	for _, tc := range needsGo {
		t.Run(tc.name, func(t *testing.T) {
			ff := &fileForge{fakeForge: answer(openPR()), contents: tc.files}
			ff.files = []string{mainGo}
			got := readOwner(t, ff, ownerTarget(githubTarget()))
			if got.Verdict != gate.Red || got.Cause != gate.CauseOwner || len(got.Reasons) != 2 ||
				got.Reasons[1] != gate.OwnerPathsNeedGo {
				t.Fatalf("Read = %+v; want RED owner ending in %q", got, gate.OwnerPathsNeedGo)
			}
			if len(got.Reasons[0]) < len(tc.reason) || got.Reasons[0][:len(tc.reason)] != tc.reason {
				t.Errorf("reason = %q, want prefix %q", got.Reasons[0], tc.reason)
			}
		})
	}
	t.Run("forge_cannot_read_files", func(t *testing.T) {
		ff := answer(openPR())
		ff.files = []string{mainGo}
		got, err := gate.Read(context.Background(), &patchForge{fakeForge: ff}, ownerTarget(githubTarget()))
		if err != nil || got.Cause != gate.CauseOwner || got.Reasons[len(got.Reasons)-1] != gate.OwnerPathsNeedGo {
			t.Fatalf("Read = %+v, %v; want RED owner", got, err)
		}
	})
	t.Run("list_read_fails", func(t *testing.T) {
		ff := &fileForge{fakeForge: answer(openPR()), err: forge.ErrNetwork}
		ff.files = []string{mainGo}
		if _, err := gate.Read(context.Background(), ff, ownerTarget(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("files_fail", func(t *testing.T) {
		ff := &fileForge{fakeForge: answer(openPR()), contents: listing(fullList)}
		ff.filesErr = forge.ErrNetwork
		if _, err := gate.Read(context.Background(), ff, ownerTarget(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
}

// TestQL16ShippedList: fanin's own owner-path list parses.
func TestQL16ShippedList(t *testing.T) {
	if globs := shippedList(t); len(globs) == 0 {
		t.Fatal("ParseOwnerPaths: no entries")
	}
}

// shippedList reads and parses the repository's own .fanin/owner-paths.
func shippedList(t *testing.T) []string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(repoRoot, ownerList))
	if err != nil {
		t.Fatal(err)
	}
	globs, err := gate.ParseOwnerPaths(body)
	if err != nil {
		t.Fatalf("ParseOwnerPaths: %v", err)
	}
	return globs
}

const (
	repoRoot = "../.."
	claudeMD = "CLAUDE.md"
)

// wall is the code that gives, carries, skips or judges a go; a trailing / names a directory.
var wall = []string{
	".fanin/", ".claude/", claudeMD,
	".github/", "Makefile", "scripts/", "quality/", ".golangci.yml",
	"internal/owner/", "internal/pathglob/", "internal/review/", "internal/gate/", "internal/scope/",
	"internal/forge/diff.go", "internal/forge/completefiles.go", "internal/forge/github/complete_files.go",
	"internal/forge/gitea/complete_files.go", "internal/forge/contexts.go", "internal/forge/latest.go",
	"internal/forge/github/files.go", "internal/forge/github/read.go", "internal/forge/github/mergebase.go",
	"internal/forge/github/basesync.go", "internal/forge/github/required.go", "internal/forge/github/workflows.go",
	"internal/forge/gitea/read.go", "internal/forge/gitea/mergebase.go", "internal/forge/gitea/basesync.go",
	"internal/forge/gitea/required.go", "internal/forge/github/github.go", "internal/forge/gitea/gitea.go",
	"internal/sched/auto_answer.go", "internal/sched/carry_go.go", "internal/sched/parked.go",
	"internal/sched/files.go", "internal/sched/blocker_accept.go", "internal/sched/pure_merge.go",
	"internal/sched/own_repo.go", "internal/sched/loop_state.go", "internal/sched/sticky_red.go",
	"internal/sched/merge_decided.go", "internal/sched/restart_result.go", "internal/sched/learn_task.go",
	"internal/sched/learn_count.go", "internal/sched/learn_limit.go",
	"internal/sched/shape_analysis.go", "internal/sched/go_current.go", "internal/sched/go_review.go",
	"internal/sched/own_sync.go", "internal/sched/moved_rounds.go", "internal/sched/gate_control.go",
	"internal/sched/merge_queue.go", "internal/forge/github/cache.go", "internal/store/loopfacts.go",
	"internal/store/restartfacts.go", "internal/store/loop.go", "internal/sched/repairs.go",
	"internal/sched/merge_held.go", "internal/sched/phase.go", "internal/sched/restart_phase.go",
	"internal/sched/ready_conflict.go", "internal/sched/ci.go", "internal/sched/reader_forward.go",
	"internal/sched/shape_pr_read.go",
}

// TestQL58ShippedListCoversTheWall: see SCENARIOS QL-58. Every file of the wall exists and the shipped list matches it, every file below
// a wall directory too, all in the owner-only part; every entry matches a file and none is covered by a wider one.
func TestQL58ShippedListCoversTheWall(t *testing.T) {
	globs := shippedList(t)
	body, err := os.ReadFile(filepath.Join(repoRoot, ownerList))
	if err != nil {
		t.Fatal(err)
	}
	list, err := gate.ParseOwnerList(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range wall {
		probe := []string{w}
		if dir, ok := strings.CutSuffix(w, "/"); ok {
			probe = filesBelow(t, dir)
		}
		for _, f := range probe {
			if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(f))); err != nil {
				t.Errorf("wall file %s: %v", f, err)
			}
			if len(scope.Inside(globs, []string{f})) == 0 {
				t.Errorf("wall file %s: no entry of %s matches it", f, ownerList)
			}
			if !slices.Contains(list.OwnerOnly([]string{f}), f) {
				t.Errorf("wall file %s: matched by the checkable part of %s; move its entry before %s", f, ownerList,
					gate.CheckableSection)
			}
		}
	}
	files := repoFiles(t)
	for i, g := range globs {
		if len(scope.Inside([]string{g}, files)) == 0 && !slices.Contains(secondGuardCheckNotBuilt, g) {
			t.Errorf("entry %s of %s matches no file of the repository; drop or correct it", g, ownerList)
		}
		others := slices.Delete(slices.Clone(globs), i, i+1)
		if len(scope.Inside(others, []string{g})) > 0 {
			t.Errorf("entry %s is covered by a wider entry; drop it", g)
		}
	}
}

// TestQL58ShippedListHoldsAllOfOwner: see SCENARIOS QL-58. internal/owner/ is one directory entry: it matches a new or
// nested file of the package too, and no entry names a single file of it (owner, 2026-12-25).
func TestQL58ShippedListHoldsAllOfOwner(t *testing.T) {
	globs := shippedList(t)
	if !slices.Contains(globs, "internal/owner/") {
		t.Errorf("%s has no entry internal/owner/", ownerList)
	}
	for _, g := range globs {
		if strings.HasPrefix(g, "internal/owner/") && g != "internal/owner/" {
			t.Errorf("entry %s names a part of internal/owner/; the directory entry covers it", g)
		}
	}
	for _, f := range []string{"internal/owner/new_rule.go", "internal/owner/sub/deep.go"} {
		if len(scope.Inside(globs, []string{f})) == 0 {
			t.Errorf("%s: no entry of %s matches it", f, ownerList)
		}
	}
}

// repoFiles lists the repository's regular files outside .git and vendor.
func repoFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "vendor") {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatalf("walk %s: %v", repoRoot, err)
	}
	return out
}

// filesBelow lists the regular files below the repo directory dir, at least one.
func filesBelow(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(repoRoot, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil || len(out) == 0 {
		t.Fatalf("wall directory %s: %d files, %v", dir, len(out), err)
	}
	return out
}

const (
	scenarioOpen = "scripts/scenario-open.txt"
	baselineJSON = "quality/baseline.json"
	otherScript  = "scripts/check.sh"
	sharedList   = fullList + "scripts/\nquality/\n"
	tightHunk    = "@@ -1,2 +1,1 @@\n a\n-b\n"
)

// sharedForge answers a PR on both forges whose list holds scripts/ and quality/; base holds the shared files.
func sharedForge(pr forge.PR, files []string, patches []forge.FilePatch) *ownerPatchForge {
	ff := answer(pr)
	ff.files = files
	contents := map[string]string{ownerList: sharedList, scenarioOpen: "a\nb\n", baselineJSON: "{}\n", otherScript: ""}
	return &ownerPatchForge{fileForge: &fileForge{fakeForge: ff, contents: contents}, patches: patches}
}

// sharedPatch is the diff of one file, hunk headers included.
func sharedPatch(file, body string) []forge.FilePatch {
	return []forge.FilePatch{{Path: file, Patch: body}}
}

func sharedTarget(t gate.Target) gate.Target {
	t = ownerTarget(t)
	t.SharedPaths = []string{scenarioOpen, baselineJSON}
	return t
}

// TestQL59SharedTightenedIsNoOwnerPath: see SCENARIOS QL-59. An exact shared ratchet file the PR only tightens is no changed owner path;
// any doubt about its patch, and any other listed file, keeps it one.
func TestQL59SharedTightenedIsNoOwnerPath(t *testing.T) {
	owned := func(files ...string) []string { return []string{"changes owner paths: " + strings.Join(files, ", ")} }
	tests := []struct {
		name    string
		files   []string
		patches []forge.FilePatch
		onBase  bool
		reasons []string
	}{
		{"tightened", []string{mainGo, scenarioOpen}, sharedPatch(scenarioOpen, tightHunk), true, nil},
		{"tightened_baseline", []string{mainGo, baselineJSON},
			sharedPatch(baselineJSON, "@@ -1,1 +1,1 @@\n-  \"max\": 12\n+  \"max\": 10\n"), true, nil},
		{"loosened", []string{mainGo, scenarioOpen}, sharedPatch(scenarioOpen, "@@ -1,2 +1,3 @@\n a\n b\n+c\n"), true,
			owned(scenarioOpen)},
		{"id_swapped_down", []string{mainGo, scenarioOpen},
			sharedPatch(scenarioOpen, "@@ -1,1 +1,1 @@\n-VF-14\tno PID cleanup yet\n+VF-9\tno PID cleanup yet\n"), true,
			owned(scenarioOpen)},
		{"id_swapped_up", []string{mainGo, scenarioOpen},
			sharedPatch(scenarioOpen, "@@ -1,1 +1,1 @@\n-VF-9\tno PID cleanup yet\n+VF-14\tno PID cleanup yet\n"), true,
			owned(scenarioOpen)},
		{"baseline_key_renamed", []string{mainGo, baselineJSON},
			sharedPatch(baselineJSON, "@@ -1,1 +1,1 @@\n-  \"max\": 12\n+  \"min\": 10\n"), true, owned(baselineJSON)},
		{"baseline_value_line_added_twice", []string{mainGo, baselineJSON},
			sharedPatch(baselineJSON, "@@ -1,1 +1,2 @@\n-  \"max\": 12\n+  \"max\": 10\n+  \"max\": 9\n"), true,
			owned(baselineJSON)},
		{"baseline_number_in_the_key", []string{mainGo, baselineJSON},
			sharedPatch(baselineJSON, "@@ -1,1 +1,1 @@\n-  \"rule14\": 3\n+  \"rule9\": 3\n"), true, owned(baselineJSON)},
		{"truncated", []string{mainGo, scenarioOpen}, sharedPatch(scenarioOpen, "@@ -1,4 +1,1 @@\n a\n-b\n"), true,
			owned(scenarioOpen)},
		{"count_omitted_and_no_newline_mark", []string{mainGo, scenarioOpen},
			sharedPatch(scenarioOpen, "@@ -1,2 +1 @@\n a\n-b\n\\ No newline at end of file\n"), true, nil},
		{"line_outside_the_hunk", []string{mainGo, scenarioOpen}, sharedPatch(scenarioOpen, "@@ -1,2 +1,1 @@\n a\nb\n"),
			true, owned(scenarioOpen)},
		{"malformed_header", []string{mainGo, scenarioOpen}, sharedPatch(scenarioOpen, "@@ -x,2 +1,1 @@\n a\n-b\n"),
			true, owned(scenarioOpen)},
		{"unclosed_header", []string{mainGo, scenarioOpen}, sharedPatch(scenarioOpen, "@@ -1,2 +1,1\n a\n-b\n"),
			true, owned(scenarioOpen)},
		{"binary", []string{mainGo, scenarioOpen}, sharedPatch(scenarioOpen, ""), true, owned(scenarioOpen)},
		{"irregular", []string{scenarioOpen}, []forge.FilePatch{{Path: scenarioOpen, Patch: tightHunk, Irregular: true}},
			true, owned(scenarioOpen)},
		{"pure_rename", []string{scenarioOpen}, []forge.FilePatch{{Path: scenarioOpen, ModeUnknown: true}}, true,
			owned(scenarioOpen)},
		{"moved_in", []string{scenarioOpen}, sharedPatch(scenarioOpen, tightHunk), false, owned(scenarioOpen)},
		{"created", []string{scenarioOpen}, sharedPatch(scenarioOpen, "@@ -0,0 +1,1 @@\n+a\n"), true, owned(scenarioOpen)},
		{"deleted", []string{scenarioOpen}, sharedPatch(scenarioOpen, "@@ -1,2 +0,0 @@\n-a\n-b\n"), true,
			owned(scenarioOpen)},
		{"no_patch", []string{scenarioOpen}, sharedPatch(mainGo, tightHunk), true, owned(scenarioOpen)},
		{"twice_in_the_diff", []string{scenarioOpen}, append(sharedPatch(scenarioOpen, tightHunk),
			sharedPatch(scenarioOpen, tightHunk)...), true, owned(scenarioOpen)},
		{"listed_but_not_shared", []string{otherScript}, sharedPatch(otherScript, tightHunk), true, owned(otherScript)},
		{"mixed_names_only_the_gate_file", []string{gateGo, scenarioOpen}, sharedPatch(scenarioOpen, tightHunk), true,
			owned(gateGo)},
	}
	forges := map[string]struct {
		pr     forge.PR
		target gate.Target
	}{
		forgeGH: {openPR(), githubTarget()},
		forgeGT: {openPR(check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, "")), giteaTarget()},
	}
	for fname, fg := range forges {
		for _, tc := range tests {
			t.Run(fname+"_"+tc.name, func(t *testing.T) {
				f := sharedForge(fg.pr, tc.files, tc.patches)
				if !tc.onBase {
					delete(f.contents, scenarioOpen)
				}
				got, err := gate.Read(context.Background(), f, sharedTarget(fg.target))
				if err != nil {
					t.Fatal(err)
				}
				if tc.reasons == nil {
					if !got.Verdict.IsGreen() || len(f.refs) < 2 {
						t.Fatalf("Read = %+v after %d file reads; want green after reading the list and the base", got,
							len(f.refs))
					}
					return
				}
				want := redAt(gate.CauseOwner, append(tc.reasons, gate.OwnerPathsNeedGo)...)
				if diff := cmp.Diff(want, got); diff != "" {
					t.Fatalf("verdict (-want +got):\n%s", diff)
				}
			})
		}
	}
}

// TestQL59ListFileNeverExempt: see SCENARIOS QL-59. The owner list itself stays an owner path even when it is in
// scope_shared_paths and the PR only removes a line of it.
func TestQL59ListFileNeverExempt(t *testing.T) {
	f := sharedForge(openPR(), []string{mainGo, ownerList}, sharedPatch(ownerList, "@@ -5,2 +5,1 @@\n scripts/\n-quality/\n"))
	target := sharedTarget(githubTarget())
	target.SharedPaths = append(target.SharedPaths, ownerList)
	got, err := gate.Read(context.Background(), f, target)
	if err != nil {
		t.Fatal(err)
	}
	want := redAt(gate.CauseOwner, "changes owner paths: "+ownerList, gate.OwnerPathsNeedGo)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("verdict (-want +got):\n%s", diff)
	}
}

// TestQL59SharedFailClosed: see SCENARIOS QL-59. An unreadable diff and a forge without diffs are errors, and a diff
// that does not show the shared file keeps it an owner path, so none makes the PR green.
func TestQL59SharedFailClosed(t *testing.T) {
	t.Run("diff_read_fails", func(t *testing.T) {
		f := sharedForge(openPR(), []string{mainGo, scenarioOpen}, nil)
		f.patchErr = forge.ErrNetwork
		if _, err := gate.Read(context.Background(), f, sharedTarget(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("base_read_fails", func(t *testing.T) {
		f := sharedForge(openPR(), []string{mainGo, scenarioOpen}, sharedPatch(scenarioOpen, tightHunk))
		f.contents = map[string]string{ownerList: sharedList}
		got, err := gate.Read(context.Background(), &baseFailForge{f}, sharedTarget(githubTarget()))
		if !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("Read = %+v, %v; want ErrUnreadable", got, err)
		}
	})
	t.Run("forge_without_diffs", func(t *testing.T) {
		f := noDiffs{sharedForge(openPR(), []string{mainGo, scenarioOpen}, nil)}
		if got, err := gate.Read(context.Background(), f, sharedTarget(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("Read = %+v, %v; want ErrUnreadable", got, err)
		}
	})
	t.Run("diff_does_not_show_the_file", func(t *testing.T) {
		f := sharedForge(openPR(), []string{mainGo, scenarioOpen}, nil)
		got := readOwner(t, f.fileForge, sharedTarget(githubTarget()))
		want := redAt(gate.CauseOwner, "changes owner paths: "+scenarioOpen, gate.OwnerPathsNeedGo)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("verdict (-want +got):\n%s", diff)
		}
	})
}

// secondGuardCheckNotBuilt are the entries of code the second guard check will add; they may match no file yet.
var secondGuardCheckNotBuilt = []string{
	"internal/guardcheck/", "internal/sched/guard_check*.go", "cmd/fanind/guard_check*.go",
	"internal/config/guard_check*.go", "internal/store/guard_check*.go", "internal/model/guard_check*.go",
}

// secondGuardCheckPaths are all entries of the second guard check: the not built ones and the code it rests on.
var secondGuardCheckPaths = append(append([]string{}, secondGuardCheckNotBuilt...),
	"internal/pathglob/", "internal/runtime/headless/", "internal/sched/gate_go_test.go")

// TestQL16ShippedListSecondGuardCheck: the list holds every path of the second guard check and has no
// [checkable] line yet, so every entry is the owner's alone.
func TestQL16ShippedListSecondGuardCheck(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", ownerList))
	if err != nil {
		t.Fatal(err)
	}
	globs, err := gate.ParseOwnerPaths(body)
	if err != nil {
		t.Fatalf("ParseOwnerPaths: %v", err)
	}
	have := map[string]bool{}
	for _, g := range globs {
		have[g] = true
	}
	for _, want := range secondGuardCheckPaths {
		if !have[want] {
			t.Errorf("owner-paths lacks %q", want)
		}
	}
	if strings.Contains(string(body), "[checkable]") {
		t.Error("owner-paths has a [checkable] line before the split of the list is built")
	}
}

// TestQL48OwnerList: the list splits at the section line, and only a path on the checkable part alone is checkable.
func TestQL48OwnerList(t *testing.T) {
	const (
		gateDir, docsDir, docFile = "internal/gate/", "docs/", "docs/x.md"
		both                      = "internal/gate/\n# guard code\n[checkable]\n\ndocs/\ninternal/gate/gate.go\n"
	)
	files := []string{gateGo, docFile, mainGo}
	tests := []struct {
		name, body                 string
		owner, checkable           []string
		ownerOnly, checkableOfList []string
	}{
		{name: "a_list_without_the_section_is_owner-only", body: "internal/gate/\ndocs/\n",
			owner: []string{gateDir, docsDir}, ownerOnly: files},
		{name: "entries_after_the_section_are_checkable", body: "internal/gate/\n [checkable] \ndocs/\n",
			owner: []string{gateDir}, checkable: []string{docsDir},
			ownerOnly: []string{gateGo, mainGo}, checkableOfList: []string{docFile}},
		{name: "a_file_both_parts_match_is_owner-only", body: both,
			owner: []string{gateDir}, checkable: []string{docsDir, gateGo},
			ownerOnly: []string{gateGo, mainGo}, checkableOfList: []string{docFile}},
		{name: "a_bracket_line_with_a_slash_is_a_glob", body: "[ab]/x\n", owner: []string{"[ab]/x"}, ownerOnly: files},
	}
	for _, tc := range tests {
		t.Run("QL-48_"+tc.name, func(t *testing.T) {
			list, err := gate.ParseOwnerList([]byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(gate.OwnerList{Owner: tc.owner, Checkable: tc.checkable}, list); diff != "" {
				t.Errorf("list (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.ownerOnly, list.OwnerOnly(files)); diff != "" {
				t.Errorf("OwnerOnly (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.checkableOfList, list.CheckableOf(files)); diff != "" {
				t.Errorf("CheckableOf (-want +got):\n%s", diff)
			}
			all, err := gate.ParseOwnerPaths([]byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(append(append([]string(nil), tc.owner...), tc.checkable...), all); diff != "" {
				t.Errorf("ParseOwnerPaths (-want +got):\n%s", diff)
			}
		})
	}
}

// TestQL48CheckablePathStillHeld: the gate holds a PR on a checkable path like one on an owner path.
func TestQL48CheckablePathStillHeld(t *testing.T) {
	t.Run("QL-48_a_PR_on_a_checkable_path_is_still_RED_with_cause_owner", func(t *testing.T) {
		ff := &fileForge{fakeForge: answer(openPR()), contents: listing("internal/gate/\n[checkable]\ndocs/\n")}
		ff.files = []string{mainGo, "docs/y.md"}
		got := readOwner(t, ff, ownerTarget(githubTarget()))
		want := checkableAt([]string{"docs/y.md"}, "changes owner paths: docs/y.md", gate.OwnerPathsNeedGo)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("verdict (-want +got):\n%s", diff)
		}
	})
}

// baseFailForge reads the owner-path list and fails every other file read.
type baseFailForge struct{ *ownerPatchForge }

func (f *baseFailForge) File(ctx context.Context, repo, ref, p string) ([]byte, error) {
	if p != ownerList {
		return nil, forge.ErrNetwork
	}
	return f.ownerPatchForge.File(ctx, repo, ref, p)
}

// TestQL48OwnerListErrors: a bad section or glob names its line and the gate holds the PR.
func TestQL48OwnerListErrors(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{"a_second_section_line", "a/\n[checkable]\nb/\n[checkable]\n", "line 4: section [checkable] stands twice"},
		{"an_unknown_section", "a/\n[checkabel]\n", "line 2: unknown section [checkabel]"},
		{"a_bad_glob_in_the_second_part", "a/\n[checkable]\n[\n", "line 3: entry \"[\" is no valid glob"},
	}
	for _, tc := range tests {
		t.Run("QL-48_"+tc.name, func(t *testing.T) {
			if _, err := gate.ParseOwnerList([]byte(tc.body)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ParseOwnerList = %v, want %q", err, tc.want)
			}
			ff := &fileForge{fakeForge: answer(openPR()), contents: listing(tc.body)}
			ff.files = []string{mainGo}
			got := readOwner(t, ff, ownerTarget(githubTarget()))
			if got.Cause != gate.CauseOwner || len(got.Reasons) != 2 || got.Reasons[1] != gate.OwnerPathsNeedGo ||
				!strings.Contains(got.Reasons[0], tc.want) {
				t.Errorf("Read = %+v, want RED owner naming %q", got, tc.want)
			}
		})
	}
}
