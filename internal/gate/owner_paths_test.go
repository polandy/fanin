package gate_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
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
			patches: onePatch(guardFile, "-max: 10\n+max: 12\n")}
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

// TestQL16ShippedList: fanin's own owner-path list parses and every entry names a path that exists.
func TestQL16ShippedList(t *testing.T) {
	root := filepath.Join("..", "..")
	body, err := os.ReadFile(filepath.Join(root, ownerList))
	if err != nil {
		t.Fatal(err)
	}
	globs, err := gate.ParseOwnerPaths(body)
	if err != nil || len(globs) == 0 {
		t.Fatalf("ParseOwnerPaths = %v, %v; want entries", globs, err)
	}
	notBuilt := map[string]bool{}
	for _, g := range secondGuardCheckNotBuilt {
		notBuilt[g] = true
	}
	for _, g := range globs {
		if notBuilt[g] {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(g))); err != nil {
			t.Errorf("entry %s: %v", g, err)
		}
	}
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
